package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/actions/scaleset"
)

// queuedRunnerMaxAge is how long an acquired job's runner may wait for the
// privacy check before its start to succeed.
const queuedRunnerMaxAge = 10 * time.Minute

// queuedRunner is a runner for an acquired job that has its configuration but
// has not started, because the privacy check before its start could not be
// made. It keeps its slot and its runner entry while it waits in its session
// loop's toStart queue.
type queuedRunner struct {
	job       *scaleset.JobAvailable
	name      string
	jitConfig string
	since     time.Time
}

// launch starts a runner once the repository is confirmed still private: the
// answer may have aged past privacyMaxAge while the job was acquired and the
// runner's configuration generated. A runner whose check cannot be made waits
// in the loop's queue; one whose repository is no longer private gives its
// slot back and ends the session with errNotPrivate.
func (s *Service) launch(ctx context.Context, loop *sessionLoop, runner queuedRunner) error {
	if err := s.requirePrivate(ctx, loop.repository); err != nil {
		if errors.Is(err, errNotPrivate) {
			s.releaseRunner(runner.name)
			return err
		}
		s.logger.Warn("could not confirm the repository is private; the runner waits", "runner", runner.name, "repository", loop.repository, "error", err)
		loop.toStart = append(loop.toStart, runner)
		return nil
	}
	started, err := s.engine.Start(ctx, s.runnerSpec(runner.name, loop.repository, runner.job.RunnerRequestID, runner.jitConfig))
	if err != nil {
		s.removeRunner(context.WithoutCancel(ctx), runner.name, "it failed to start")
		s.runnerFailed(runner.name, loop.repository, err)
		return nil
	}
	s.runners.setID(runner.name, started.ID)
	s.logger.Info("runner started", "runner", runner.name, "repository", loop.repository, "requestId", runner.job.RunnerRequestID)
	return nil
}

// startQueued tries again to start the loop's waiting runners. One that has
// waited longer than queuedRunnerMaxAge gives its slot back instead.
func (s *Service) startQueued(ctx context.Context, loop *sessionLoop) error {
	queued := loop.toStart
	loop.toStart = nil
	for i, runner := range queued {
		if s.now().Sub(runner.since) > queuedRunnerMaxAge {
			s.runnerFailed(runner.name, loop.repository, fmt.Errorf("%s could not be confirmed private for %v", loop.repository, queuedRunnerMaxAge))
			continue
		}
		if err := s.launch(ctx, loop, runner); err != nil {
			loop.toStart = append(loop.toStart, queued[i+1:]...)
			return err
		}
	}
	return nil
}

// abandon gives back the slots of the runners a stopped loop leaves waiting
// when no loop takes its place.
func (s *Service) abandon(loop *sessionLoop) {
	if loop == nil {
		return
	}
	for _, runner := range loop.toStart {
		s.releaseRunner(runner.name)
	}
	loop.toStart = nil
}
