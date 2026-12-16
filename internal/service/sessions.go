package service

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
)

// sessionLoop holds one enrolled repository's message session: it opens the
// session, reopening it with backoff when it drops, and serves its messages.
type sessionLoop struct {
	repository string
	scaleSetID int
	cancel     context.CancelFunc
	done       chan struct{}

	mu        sync.Mutex
	state     api.SessionState
	since     time.Time
	lastError string
	stats     *scaleset.RunnerScaleSetStatistic

	pending pendingOffers
	// toStart is touched only by the loop's goroutine, and by whoever stopped
	// the loop once it is done; so are the fields below.
	toStart []queuedRunner
	// acquiredSinceStats counts the jobs acquired since GitHub last reported
	// statistics, which will count them assigned.
	acquiredSinceStats int
	startsHeldUntil    time.Time
}

type sessionView struct {
	repository string
	scaleSetID int
	state      api.SessionState
	since      time.Time
	lastError  string
}

func (l *sessionLoop) setState(state api.SessionState, at time.Time) {
	if l.state != state {
		l.state, l.since = state, at
	}
}

func (l *sessionLoop) connected(stats *scaleset.RunnerScaleSetStatistic, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.setState(api.Connected, at)
	if stats != nil {
		l.stats, l.acquiredSinceStats = stats, 0
	}
}

func (l *sessionLoop) failed(err error, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := api.BackingOff
	if failure.Is(err, failure.Conflict) {
		state = api.Conflict
	}
	l.setState(state, at)
	l.lastError = err.Error()
}

// setStats keeps the latest statistics GitHub sent; idle polls send none.
func (l *sessionLoop) setStats(stats *scaleset.RunnerScaleSetStatistic) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stats, l.acquiredSinceStats = stats, 0
}

// refresh takes fresh statistics GitHub reported outside a message. It may
// run beside the loop, so it leaves the loop's count of acquisitions alone.
func (l *sessionLoop) refresh(stats *scaleset.RunnerScaleSetStatistic) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stats = stats
}

// assignedJobs is the latest TotalAssignedJobs GitHub reported, 0 before any.
func (l *sessionLoop) assignedJobs() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stats == nil {
		return 0
	}
	return l.stats.TotalAssignedJobs
}

func (l *sessionLoop) startsHeld(now time.Time) bool { return now.Before(l.startsHeldUntil) }

func (l *sessionLoop) view() sessionView {
	l.mu.Lock()
	defer l.mu.Unlock()
	return sessionView{l.repository, l.scaleSetID, l.state, l.since, l.lastError}
}

// sessions are the running session loops, at most one per enrolled
// repository: two would contend for the one message session GitHub allows.
type sessions struct {
	mu     sync.Mutex
	loops  map[string]*sessionLoop
	closed bool
}

func newSessions() *sessions { return &sessions{loops: map[string]*sessionLoop{}} }

func (s *sessions) add(loop *sessionLoop) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return failure.New(failure.Unavailable, "the service is stopping")
	}
	if s.loops[loop.repository] != nil {
		return failure.New(failure.Conflict, "%s already has a message session loop", loop.repository)
	}
	s.loops[loop.repository] = loop
	return nil
}

func (s *sessions) remove(repository string) *sessionLoop {
	s.mu.Lock()
	defer s.mu.Unlock()
	loop := s.loops[repository]
	delete(s.loops, repository)
	return loop
}

func (s *sessions) has(repository string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loops[repository] != nil
}

func (s *sessions) hasPendingOffers(repository string) bool {
	s.mu.Lock()
	loop := s.loops[repository]
	s.mu.Unlock()
	return loop != nil && loop.pending.size() > 0
}

// refresh gives the repository's session fresh statistics, if it has one.
func (s *sessions) refresh(repository string, stats *scaleset.RunnerScaleSetStatistic) {
	s.mu.Lock()
	loop := s.loops[repository]
	s.mu.Unlock()
	if loop != nil {
		loop.refresh(stats)
	}
}

func (s *sessions) stats(repository string) *scaleset.RunnerScaleSetStatistic {
	s.mu.Lock()
	loop := s.loops[repository]
	s.mu.Unlock()
	if loop == nil {
		return nil
	}
	loop.mu.Lock()
	defer loop.mu.Unlock()
	return loop.stats
}

// views lists every session, sorted by repository.
func (s *sessions) views() []sessionView {
	s.mu.Lock()
	loops := make([]*sessionLoop, 0, len(s.loops))
	for _, loop := range s.loops {
		loops = append(loops, loop)
	}
	s.mu.Unlock()
	views := make([]sessionView, 0, len(loops))
	for _, loop := range loops {
		views = append(views, loop.view())
	}
	sort.Slice(views, func(i, j int) bool { return views[i].repository < views[j].repository })
	return views
}

// stopAll stops every loop for good, so no loop starts after it, and returns
// the stopped loops.
func (s *sessions) stopAll() map[string]*sessionLoop {
	s.mu.Lock()
	s.closed = true
	loops := s.loops
	s.loops = map[string]*sessionLoop{}
	s.mu.Unlock()
	for _, loop := range loops {
		loop.cancel()
	}
	for _, loop := range loops {
		<-loop.done
	}
	return loops
}
