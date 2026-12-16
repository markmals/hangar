package service

import (
	"context"
	"errors"
	"strings"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

// errNotPrivate ends a repository's session when its privacy re-check finds
// it public; the repository is then disabled.
var errNotPrivate = errors.New("the repository is no longer private")

// handleMessage acts on one message. Every step is idempotent, because GitHub
// redelivers a message until it is acknowledged; an error leaves the message
// unacknowledged and drops the session.
func (s *Service) handleMessage(ctx context.Context, loop *sessionLoop, session github.Session, message *scaleset.RunnerScaleSetMessage) error {
	if message.Statistics != nil {
		loop.setStats(message.Statistics)
	}
	if err := s.acquireAvailable(ctx, loop, session, message.JobAvailableMessages); err != nil {
		return err
	}
	for _, started := range message.JobStartedMessages {
		if err := s.jobStarted(ctx, loop.repository, started); err != nil {
			return err
		}
	}
	for _, completed := range message.JobCompletedMessages {
		loop.pending.drop(completed.RunnerRequestID)
		if err := s.jobCompleted(ctx, loop.repository, completed); err != nil {
			return err
		}
	}
	return nil
}

// acquireAvailable keeps the offered jobs not yet acquired pending, then
// acquires as many pending offers as there are free slots.
func (s *Service) acquireAvailable(ctx context.Context, loop *sessionLoop, session github.Session, offered []*scaleset.JobAvailable) error {
	fresh, err := s.unseenJobs(ctx, loop.repository, offered)
	if err != nil {
		return err
	}
	loop.pending.add(fresh, s.now())
	return s.acquirePending(ctx, loop, session)
}

// acquirePending acquires the session's pending offers, oldest first, as many
// as there are free slots, after confirming the repository is still private,
// and starts one runner for each job GitHub grants. An offer GitHub does not
// grant is dropped: the job is no longer its scale set's to take.
func (s *Service) acquirePending(ctx context.Context, loop *sessionLoop, session github.Session) error {
	loop.pending.expire(s.now().Add(-pendingOfferMaxAge))
	reserved := s.slots.reserve(loop.pending.size())
	if reserved == 0 {
		return nil
	}
	if err := s.requirePrivate(ctx, loop.repository); err != nil {
		s.slots.release(reserved)
		return err
	}
	offers := loop.pending.oldest(reserved)
	granted, err := session.AcquireJobs(ctx, requestIDs(offers))
	if err != nil {
		s.slots.release(reserved)
		return err
	}
	loop.pending.dropOldest(reserved)
	jobs := grantedJobs(offers, granted)
	s.slots.release(reserved - len(jobs))
	return s.startAcquired(ctx, loop, jobs)
}

// startAcquired records each acquired job and starts its runner, in the slots
// reserved for them; a job it does not reach gives its slot back.
func (s *Service) startAcquired(ctx context.Context, loop *sessionLoop, jobs []*scaleset.JobAvailable) error {
	for i, job := range jobs {
		if err := s.recordAcquired(ctx, loop.repository, job); err != nil {
			s.slots.release(len(jobs) - i)
			return err
		}
		if err := s.startRunner(ctx, loop, job); err != nil {
			s.slots.release(len(jobs) - i - 1)
			return err
		}
	}
	return nil
}

// unseenJobs drops offers of jobs already acquired: a redelivered message
// must not acquire a job twice.
func (s *Service) unseenJobs(ctx context.Context, repository string, offered []*scaleset.JobAvailable) ([]*scaleset.JobAvailable, error) {
	seen := map[int64]bool{}
	var fresh []*scaleset.JobAvailable
	for _, job := range offered {
		if seen[job.RunnerRequestID] {
			continue
		}
		seen[job.RunnerRequestID] = true
		_, acquired, err := s.state.Job(ctx, repository, job.RunnerRequestID)
		if err != nil {
			return nil, err
		}
		if !acquired {
			fresh = append(fresh, job)
		}
	}
	return fresh, nil
}

func requestIDs(jobs []*scaleset.JobAvailable) []int64 {
	ids := make([]int64, len(jobs))
	for i, job := range jobs {
		ids[i] = job.RunnerRequestID
	}
	return ids
}

func grantedJobs(offered []*scaleset.JobAvailable, granted []int64) []*scaleset.JobAvailable {
	grants := map[int64]bool{}
	for _, id := range granted {
		grants[id] = true
	}
	var jobs []*scaleset.JobAvailable
	for _, job := range offered {
		if grants[job.RunnerRequestID] {
			jobs = append(jobs, job)
		}
	}
	return jobs
}

func (s *Service) recordAcquired(ctx context.Context, repository string, job *scaleset.JobAvailable) error {
	_, err := s.state.InsertJob(ctx, state.Job{
		Repository:  repository,
		RequestID:   job.RunnerRequestID,
		JobID:       job.JobID,
		Workflow:    s.workflowName(ctx, repository, job.JobWorkflowRef),
		WorkflowRef: job.JobWorkflowRef,
		Name:        job.JobDisplayName,
		RunID:       job.WorkflowRunID,
		AcquiredAt:  s.now(),
	})
	return err
}

// workflowName is the name of the job's workflow, or its path when GitHub
// cannot say.
func (s *Service) workflowName(ctx context.Context, repository, workflowRef string) string {
	path := workflowPath(workflowRef)
	owner, name := splitRepository(repository)
	workflow, err := s.rest.WorkflowName(ctx, owner, name, path)
	if err != nil {
		s.logger.Warn("could not read the workflow's name; recording its path", "repository", repository, "path", path, "error", err)
		return path
	}
	return workflow
}

// workflowPath takes the file's path from a job workflow ref such as
// owner/repo/.github/workflows/ci.yml@refs/heads/main.
func workflowPath(workflowRef string) string {
	path, _, _ := strings.Cut(workflowRef, "@")
	if i := strings.Index(path, ".github/"); i >= 0 {
		return path[i:]
	}
	return path
}

func (s *Service) jobStarted(ctx context.Context, repository string, message *scaleset.JobStarted) error {
	container := s.runners.markJobStarted(message.RunnerName)
	return s.state.StartJob(ctx, repository, message.RunnerRequestID, message.RunnerName, container, s.now())
}

func (s *Service) jobCompleted(ctx context.Context, repository string, message *scaleset.JobCompleted) error {
	if err := s.state.FinishJob(ctx, repository, message.RunnerRequestID, message.Result, s.now()); err != nil {
		return err
	}
	if s.runners.has(message.RunnerName) {
		s.removeRunner(ctx, message.RunnerName, "its job completed")
	}
	return nil
}
