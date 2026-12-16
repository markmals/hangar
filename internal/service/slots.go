package service

import (
	"context"
	"sync"
)

// slots counts the pool's job slots in use, shared by every session: one per
// runner, held from the reservation made to start it until its exit. Each
// poll registers the capacity free when it starts; when capacity changes,
// every poll in flight registered with another is interrupted, so its session
// tends and polls again with the new capacity. Interrupting a poll loses
// nothing: a message leaves the queue only when it is acknowledged.
type slots struct {
	mu       sync.Mutex
	total    int
	used     int
	hasImage bool
	stopping bool
	polls    map[*inFlightPoll]struct{}
}

type inFlightPoll struct {
	capacity  int
	interrupt context.CancelFunc
}

func newSlots(total int) *slots {
	return &slots{total: total, polls: map[*inFlightPoll]struct{}{}}
}

// beginPoll returns the capacity a poll reports and registers the poll until
// end is called, so a change in capacity interrupts it.
func (s *slots) beginPoll(interrupt context.CancelFunc) (capacity int, end func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	poll := &inFlightPoll{capacity: s.capacityLocked(), interrupt: interrupt}
	s.polls[poll] = struct{}{}
	return poll.capacity, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.polls, poll)
	}
}

// reserve takes up to want free slots and returns how many it took.
func (s *slots) reserve(want int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	granted := min(want, s.capacityLocked())
	if granted > 0 {
		s.used += granted
		s.changedLocked()
	}
	return granted
}

func (s *slots) release(count int) {
	if count == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used -= count
	s.changedLocked()
}

// setImageReady opens the slots once a runner image exists; without one the
// capacity is zero.
func (s *slots) setImageReady(ready bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hasImage = ready
	s.changedLocked()
}

// stop makes the capacity zero for good.
func (s *slots) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopping = true
	s.changedLocked()
}

// free is the capacity a poll would report now.
func (s *slots) free() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.capacityLocked()
}

func (s *slots) usage() (used, total int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used, s.total
}

func (s *slots) capacityLocked() int {
	if !s.hasImage || s.stopping {
		return 0
	}
	return s.total - s.used
}

func (s *slots) changedLocked() {
	capacity := s.capacityLocked()
	for poll := range s.polls {
		if poll.capacity != capacity {
			poll.interrupt()
			delete(s.polls, poll)
		}
	}
}
