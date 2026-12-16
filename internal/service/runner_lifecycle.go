package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/state"
)

func newRunnerName(label string) string {
	suffix := make([]byte, 4)
	rand.Read(suffix)
	return label + "-" + hex.EncodeToString(suffix)
}

// startRunner starts one of the repository's runners, in the slot reserved
// for it; a runner that does not start gives the slot back, and one whose
// repository is no longer private ends the session (see launch).
func (s *Service) startRunner(ctx context.Context, loop *sessionLoop) error {
	name := newRunnerName(s.config.Pool.Label)
	s.runners.add(&runner{name: name, repository: loop.repository, startedAt: s.now()})
	jitConfig, err := s.scaleSets.JITConfig(ctx, loop.repository, loop.scaleSetID, name)
	if err != nil {
		s.runnerFailed(loop, name, err)
		return nil
	}
	return s.launch(ctx, loop, queuedRunner{name: name, jitConfig: jitConfig, since: s.now()})
}

func (s *Service) runnerSpec(name, repository, jitConfig string) engine.Spec {
	pool := s.config.Pool
	return engine.Spec{
		Name:      name,
		Image:     s.currentImage().Reference,
		JITConfig: jitConfig,
		Limits:    engine.Limits{MemoryBytes: pool.MemoryBytes, CPUs: pool.CPUs, Processes: pool.Processes},
		Network:   pool.Network,
		Labels:    map[string]string{engine.LabelRepository: repository},
	}
}

// runnerFailed gives back the slot of a runner that did not start, records
// why, and holds the session's starts for startRetryDelay.
func (s *Service) runnerFailed(loop *sessionLoop, name string, err error) {
	s.releaseRunner(name)
	loop.startsHeldUntil = s.now().Add(startRetryDelay)
	s.recordEvent(state.EventError, loop.repository, fmt.Sprintf("runner %s did not start: %v", name, err))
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

// sweepRunners removes runners past the job time limit and, of the runners
// GitHub gave no job within the idle limit, as many as their repository has
// idle runners beyond the jobs waiting for one, oldest first. It asks GitHub
// only about repositories with a runner past the idle limit.
func (s *Service) sweepRunners(ctx context.Context) {
	now := s.now()
	idle := map[string][]runner{}
	for _, live := range s.runners.snapshot() {
		age := now.Sub(live.startedAt)
		switch {
		case age >= s.config.Pool.JobTimeout:
			s.removeRunner(ctx, live.name, "it reached the job time limit")
		case !live.jobStarted && age >= idleRunnerTimeout:
			idle[live.repository] = append(idle[live.repository], live)
		}
	}
	for repository, candidates := range idle {
		surplus, err := s.idleSurplus(ctx, repository)
		if err != nil {
			s.logger.Warn("could not read the scale set's statistics; its idle runners stay", "repository", repository, "error", err)
			continue
		}
		slices.SortFunc(candidates, func(a, b runner) int { return a.startedAt.Compare(b.startedAt) })
		for _, idler := range candidates[:max(0, min(len(candidates), surplus))] {
			s.removeRunner(ctx, idler.name, "it stayed idle with no job waiting")
		}
	}
}

// idleSurplus is how many of the repository's idle runners exceed the jobs
// waiting for a runner (assigned less running) in its scale set's fresh
// statistics: a session's statistics arrive only with messages and can stay
// stale. The session takes the fresh ones too, so it starts no replacement
// for a runner the sweep removes. Without statistics there is no surplus;
// without a scale set, no job can come, so every idle runner is surplus.
func (s *Service) idleSurplus(ctx context.Context, repository string) (int, error) {
	set, err := s.scaleSets.Get(ctx, repository, s.config.Pool.Label)
	if err != nil {
		return 0, err
	}
	live, busy := s.runners.countFor(repository)
	switch {
	case set == nil:
		return live - busy, nil
	case set.Statistics == nil:
		return 0, nil
	}
	s.sessions.refresh(repository, set.Statistics)
	return (live - busy) - (set.Statistics.TotalAssignedJobs - set.Statistics.TotalRunningJobs), nil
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
