package service

import (
	"sync"
	"time"
)

// runner is a live runner: one held slot, from its start until its exit.
type runner struct {
	name       string
	repository string
	id         string
	startedAt  time.Time
	jobStarted bool
}

type runners struct {
	mu     sync.Mutex
	byName map[string]*runner
	// removed is closed and replaced whenever a runner is removed.
	removed chan struct{}
}

func newRunners() *runners {
	return &runners{byName: map[string]*runner{}, removed: make(chan struct{})}
}

func (r *runners) add(added *runner) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byName[added.name] = added
}

// remove forgets a runner and reports whether it was live.
func (r *runners) remove(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byName[name] == nil {
		return false
	}
	delete(r.byName, name)
	close(r.removed)
	r.removed = make(chan struct{})
	return true
}

func (r *runners) setID(name, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if live := r.byName[name]; live != nil {
		live.id = id
	}
}

// markJobStarted records that the runner took a job and returns its engine
// ID, or "" when the runner is not one of ours.
func (r *runners) markJobStarted(name string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	live := r.byName[name]
	if live == nil {
		return ""
	}
	live.jobStarted = true
	return live.id
}

func (r *runners) has(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byName[name] != nil
}

func (r *runners) snapshot() []runner {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := make([]runner, 0, len(r.byName))
	for _, live := range r.byName {
		all = append(all, *live)
	}
	return all
}

func (r *runners) names() []string {
	var names []string
	for _, live := range r.snapshot() {
		names = append(names, live.name)
	}
	return names
}

// countFor counts the repository's live runners and those running a job.
func (r *runners) countFor(repository string) (live, busy int) {
	for _, each := range r.snapshot() {
		if each.repository != repository {
			continue
		}
		live++
		if each.jobStarted {
			busy++
		}
	}
	return live, busy
}

// waitEmpty waits up to timeout for every runner to exit and reports whether
// they did.
func (r *runners) waitEmpty(timeout time.Duration) bool {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		empty, removed := len(r.byName) == 0, r.removed
		r.mu.Unlock()
		if empty {
			return true
		}
		select {
		case <-removed:
		case <-deadline.C:
			return false
		}
	}
}
