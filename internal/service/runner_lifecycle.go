package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/state"
)

// labelRequestID labels a runner with the request ID of the job it was
// started for. GitHub may give the runner any job of its scale set.
const labelRequestID = "dev.hangar.request-id"

func newRunnerName(label string) string {
	suffix := make([]byte, 4)
	rand.Read(suffix)
	return label + "-" + hex.EncodeToString(suffix)
}

// startRunner starts one runner for an acquired job, in the slot reserved for
// it; a runner that does not start gives the slot back. The privacy answer
// may have aged past privacyMaxAge since the job was acquired, so it is
// confirmed again just before the start; the error ends the session.
func (s *Service) startRunner(ctx context.Context, loop *sessionLoop, job *scaleset.JobAvailable) error {
	name := newRunnerName(s.config.Pool.Label)
	s.runners.add(&runner{name: name, repository: loop.repository, startedAt: s.now()})
	jitConfig, err := s.scaleSets.JITConfig(ctx, loop.repository, loop.scaleSetID, name)
	if err != nil {
		s.runnerFailed(name, loop.repository, err)
		return nil
	}
	if err := s.requirePrivate(ctx, loop.repository); err != nil {
		s.releaseRunner(name)
		return err
	}
	started, err := s.engine.Start(ctx, s.runnerSpec(name, loop.repository, job.RunnerRequestID, jitConfig))
	if err != nil {
		s.removeRunner(context.WithoutCancel(ctx), name, "it failed to start")
		s.runnerFailed(name, loop.repository, err)
		return nil
	}
	s.runners.setID(name, started.ID)
	s.logger.Info("runner started", "runner", name, "repository", loop.repository, "requestId", job.RunnerRequestID)
	return nil
}

func (s *Service) runnerSpec(name, repository string, requestID int64, jitConfig string) engine.Spec {
	pool := s.config.Pool
	return engine.Spec{
		Name:      name,
		Image:     s.currentImage().Reference,
		JITConfig: jitConfig,
		Limits:    engine.Limits{MemoryBytes: pool.MemoryBytes, CPUs: pool.CPUs, Processes: pool.Processes},
		Network:   pool.Network,
		Labels:    map[string]string{engine.LabelRepository: repository, labelRequestID: strconv.FormatInt(requestID, 10)},
	}
}

func (s *Service) runnerFailed(name, repository string, err error) {
	s.releaseRunner(name)
	s.recordEvent(state.EventError, repository, fmt.Sprintf("runner %s did not start: %v", name, err))
}

// releaseRunner forgets a runner that did not start and gives its slot back.
func (s *Service) releaseRunner(name string) {
	if s.runners.remove(name) {
		s.slots.release(1)
	}
}

// removeRunner asks the engine to remove a runner; its exit releases the slot.
func (s *Service) removeRunner(ctx context.Context, name, reason string) {
	s.logger.Info("removing runner", "runner", name, "reason", reason)
	if err := s.engine.Remove(ctx, name); err != nil {
		s.logger.Error("could not remove runner", "runner", name, "error", err)
	}
}

func (s *Service) watchExits(ctx context.Context) {
	exits := s.engine.Exits()
	for {
		select {
		case <-ctx.Done():
			return
		case exit, open := <-exits:
			if !open {
				return
			}
			s.runnerExited(exit)
		}
	}
}

func (s *Service) runnerExited(exit engine.Exit) {
	if !s.runners.remove(exit.Name) {
		return
	}
	s.slots.release(1)
	s.logger.Info("runner exited", "runner", exit.Name, "exitCode", exit.ExitCode, "error", exit.Error)
	s.removeRunner(context.Background(), exit.Name, "it exited")
	s.requestDrainCheck()
}

// sweepRunners removes runners past the job time limit, and idle runners
// GitHub gave no job while no job waits for one.
func (s *Service) sweepRunners(ctx context.Context) {
	now := s.now()
	for _, live := range s.runners.snapshot() {
		age := now.Sub(live.startedAt)
		switch {
		case age >= s.config.Pool.JobTimeout:
			s.removeRunner(ctx, live.name, "it reached the job time limit")
		case !live.jobStarted && age >= idleRunnerTimeout && !s.jobsWaiting(live.repository):
			s.removeRunner(ctx, live.name, "it stayed idle with no job waiting")
		}
	}
}

// jobsWaiting reports whether the repository's latest statistics show jobs
// assigned to its scale set and not yet running.
func (s *Service) jobsWaiting(repository string) bool {
	stats := s.sessions.stats(repository)
	return stats == nil || stats.TotalAssignedJobs-stats.TotalRunningJobs > 0
}

func (s *Service) removeLeftoverRunners(ctx context.Context) error {
	leftovers, err := s.engine.List(ctx)
	if err != nil {
		return fmt.Errorf("list leftover runners: %w", err)
	}
	for _, leftover := range leftovers {
		if err := s.engine.Remove(ctx, leftover.Name); err != nil {
			return fmt.Errorf("remove leftover runner %s: %w", leftover.Name, err)
		}
		s.logger.Info("removed a runner left from before", "runner", leftover.Name)
	}
	return nil
}
