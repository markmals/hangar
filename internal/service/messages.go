package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

// errNotPrivate ends a repository's session when its privacy re-check finds
// it public; the repository is then disabled.
var errNotPrivate = errors.New("the repository is no longer private")

// handleMessage acts on one message: it acquires offered jobs first, then
// records the jobs' history. The session starts runners from the statistics
// before its next poll. Every step is idempotent, because GitHub redelivers a
// message until it is acknowledged; an error leaves the message
// unacknowledged and drops the session.
func (s *Service) handleMessage(ctx context.Context, loop *sessionLoop, session github.Session, message *scaleset.RunnerScaleSetMessage) error {
	s.logMessage(loop.repository, message)
	if message.Statistics != nil {
		loop.setStats(message.Statistics)
	}
	if err := s.acquireAvailable(ctx, loop, session, message.JobAvailableMessages); err != nil {
		return err
	}
	for _, assigned := range message.JobAssignedMessages {
		loop.pending.drop(assigned.JobID)
		if err := s.recordJob(ctx, loop.repository, assigned.JobMessageBase); err != nil {
			return err
		}
	}
	for _, started := range message.JobStartedMessages {
		if err := s.jobStarted(ctx, loop.repository, started); err != nil {
			return err
		}
	}
	for _, completed := range message.JobCompletedMessages {
		loop.pending.drop(completed.JobID)
		if err := s.jobCompleted(ctx, loop.repository, completed); err != nil {
			return err
		}
	}
	return nil
}

// logMessage records what a message carried, so the journal shows how GitHub
// drove the pool: its statistics and each job message's kind, request and job.
func (s *Service) logMessage(repository string, message *scaleset.RunnerScaleSetMessage) {
	var jobs []string
	add := func(kind string, base scaleset.JobMessageBase) {
		jobs = append(jobs, fmt.Sprintf("%s request=%d job=%s %q", kind, base.RunnerRequestID, base.JobID, base.JobDisplayName))
	}
	for _, m := range message.JobAvailableMessages {
		add("available", m.JobMessageBase)
	}
	for _, m := range message.JobAssignedMessages {
		add("assigned", m.JobMessageBase)
	}
	for _, m := range message.JobStartedMessages {
		add("started", m.JobMessageBase)
	}
	for _, m := range message.JobCompletedMessages {
		add("completed", m.JobMessageBase)
	}
	attrs := []any{"repository", repository, "messageId", message.MessageID, "jobs", jobs}
	if stats := message.Statistics; stats != nil {
		attrs = append(attrs, "assigned", stats.TotalAssignedJobs, "running", stats.TotalRunningJobs, "available", stats.TotalAvailableJobs)
	}
	s.logger.Info("message", attrs...)
}

// acquireAvailable keeps the offered jobs not yet recorded pending, then
// acquires as many pending offers as there is room for.
func (s *Service) acquireAvailable(ctx context.Context, loop *sessionLoop, session github.Session, offered []*scaleset.JobAvailable) error {
	fresh, err := s.unseenJobs(ctx, loop.repository, offered)
	if err != nil {
		return err
	}
	loop.pending.add(fresh, s.now())
	return s.acquirePending(ctx, loop, session)
}

// acquirePending acquires the session's pending offers, oldest first, as many
// as acquireRoom allows, after confirming the repository is still private,
// and records each job GitHub grants. Acquiring holds no slot and starts no
// runner: GitHub then counts the job assigned, and the session provisions
// from that. An offer GitHub does not grant is dropped: the job is no longer
// its scale set's to take.
func (s *Service) acquirePending(ctx context.Context, loop *sessionLoop, session github.Session) error {
	loop.pending.expire(s.now().Add(-pendingOfferMaxAge))
	count := min(loop.pending.size(), s.acquireRoom(loop, s.slots.free()))
	if count <= 0 {
		return nil
	}
	if err := s.requirePrivate(ctx, loop.repository); err != nil {
		return err
	}
	offers := loop.pending.oldest(count)
	granted, err := session.AcquireJobs(ctx, requestIDs(offers))
	if err != nil {
		return err
	}
	loop.pending.dropOldest(count)
	jobs := grantedJobs(offers, granted)
	loop.acquiredSinceStats += len(jobs)
	for _, job := range jobs {
		if err := s.recordJob(ctx, loop.repository, job.JobMessageBase); err != nil {
			return err
		}
	}
	return nil
}

// unseenJobs drops offers of jobs already recorded: a redelivered message
// must not acquire a job twice, nor one GitHub already assigned. It drops
// offers without a request ID too: AcquireJobs takes request IDs.
func (s *Service) unseenJobs(ctx context.Context, repository string, offered []*scaleset.JobAvailable) ([]*scaleset.JobAvailable, error) {
	seen := map[string]bool{}
	var fresh []*scaleset.JobAvailable
	for _, job := range offered {
		if seen[job.JobID] || job.RunnerRequestID == 0 {
			continue
		}
		seen[job.JobID] = true
		_, acquired, err := s.state.Job(ctx, repository, job.JobID)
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

// recordJob records a job assigned to the repository's scale set, once, by
// its job ID: an assigned job may also have been offered, GitHub redelivers
// messages, and it sends request ID 0 for a job it assigns without an offer.
func (s *Service) recordJob(ctx context.Context, repository string, job scaleset.JobMessageBase) error {
	_, found, err := s.state.Job(ctx, repository, job.JobID)
	if err != nil || found {
		return err
	}
	_, err = s.state.InsertJob(ctx, state.Job{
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
	if err := s.recordJob(ctx, repository, message.JobMessageBase); err != nil {
		return err
	}
	container := s.runners.markJobStarted(message.RunnerName)
	return s.state.StartJob(ctx, repository, message.JobID, message.RunnerName, container, s.orNow(message.RunnerAssignTime))
}

// orNow is GitHub's time for a job event when the message carries one: a
// started message often arrives with the job's completion, long after the
// job began.
func (s *Service) orNow(at time.Time) time.Time {
	if at.IsZero() {
		return s.now()
	}
	return at
}

func (s *Service) jobCompleted(ctx context.Context, repository string, message *scaleset.JobCompleted) error {
	if err := s.recordJob(ctx, repository, message.JobMessageBase); err != nil {
		return err
	}
	if err := s.state.FinishJob(ctx, repository, message.JobID, message.Result, s.orNow(message.FinishTime)); err != nil {
		return err
	}
	if s.runners.has(message.RunnerName) {
		s.removeRunner(ctx, message.RunnerName, "its job completed")
	}
	return nil
}
