package service

import (
	"context"
	"time"
)

// startRetryDelay is how long a session starts no runner after one failed to
// start.
const startRetryDelay = 30 * time.Second

// provision starts a runner for each job GitHub reports assigned to the
// repository's scale set that no live runner covers, as many as there are
// free slots. JIT runners are generic: GitHub gives each one any job assigned
// to the scale set. A runner that fails to start holds further starts for
// startRetryDelay.
func (s *Service) provision(ctx context.Context, loop *sessionLoop) error {
	if loop.startsHeld(s.now()) {
		return nil
	}
	reserved := s.slots.reserve(s.unstaffed(loop))
	for i := range reserved {
		if loop.startsHeld(s.now()) {
			s.slots.release(reserved - i)
			return nil
		}
		if err := s.startRunner(ctx, loop); err != nil {
			s.slots.release(reserved - i - 1)
			return err
		}
	}
	return nil
}

// unstaffed is how many jobs assigned to the repository's scale set no live
// runner covers: started, waiting to start, or running, and not yet exited.
func (s *Service) unstaffed(loop *sessionLoop) int {
	live, _ := s.runners.countFor(loop.repository)
	return max(0, loop.assignedJobs()-live)
}

// acquireRoom is how many more offered jobs the session may acquire: the free
// slots less those its assigned jobs, and the jobs it acquired since GitHub
// last reported statistics, still need.
func (s *Service) acquireRoom(loop *sessionLoop, free int) int {
	live, _ := s.runners.countFor(loop.repository)
	return free - max(0, loop.assignedJobs()+loop.acquiredSinceStats-live)
}

// hasWork reports whether the session can start a runner or acquire an offer
// in the free slots, so it should do that before it polls.
func (s *Service) hasWork(loop *sessionLoop, free int) bool {
	switch {
	case free == 0:
		return false
	case s.unstaffed(loop) > 0 && !loop.startsHeld(s.now()):
		return true
	}
	return loop.pending.size() > 0 && s.acquireRoom(loop, free) > 0
}
