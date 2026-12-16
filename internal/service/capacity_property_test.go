package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"pgregory.net/rapid"

	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/state"
)

// TestSlotInvariantsHoldForAnyInterleaving drives three scale sets with random
// sequences of available, started and completed jobs and runner exits, and
// checks after every step that no more runners live than there are slots,
// that no poll reported more capacity than was free, and that every held slot
// belongs to a live runner.
func TestSlotInvariantsHoldForAnyInterleaving(t *testing.T) {
	repositories := []string{"markmals/ref", "markmals/trove", "markmals/boxie"}
	root := t.TempDir()
	run := 0
	rapid.Check(t, func(rt *rapid.T) {
		run++
		dir := filepath.Join(root, fmt.Sprint(run))
		if err := os.Mkdir(dir, 0o755); err != nil {
			rt.Fatalf("mkdir: %v", err)
		}
		slots := rapid.IntRange(1, 3).Draw(rt, "slots")
		h := newHarness(rt, dir, func(c *config.Config) {
			c.Pool.Slots = slots
			c.Service.StopGrace = 0
		})

		var mu sync.Mutex
		var overReported []string
		h.gh.onPoll = func(ctx context.Context, repository string, capacity int) {
			live := h.engine.live()
			if ctx.Err() == nil && capacity > slots-live {
				mu.Lock()
				overReported = append(overReported, fmt.Sprintf("%s polled with %d free of %d, %d live", repository, capacity, slots, live))
				mu.Unlock()
			}
		}
		h.start()
		for _, repository := range repositories {
			h.enable(repository, orion)
		}

		nextRequest := int64(0)
		jobOf := map[string]int64{} // runner → the request it started
		offer := func(rt *rapid.T, repository string) int {
			count := rapid.IntRange(1, 3).Draw(rt, "jobs")
			ids := make([]int64, count)
			for i := range ids {
				nextRequest++
				ids[i] = nextRequest
			}
			return h.gh.post(repository, available(repository, ids...))
		}
		repositoryOf := func(runner string) string { return h.engine.spec(runner).Labels[engine.LabelRepository] }

		rt.Repeat(map[string]func(*rapid.T){
			"available": func(rt *rapid.T) {
				repository := rapid.SampledFrom(repositories).Draw(rt, "repository")
				id := offer(rt, repository)
				h.eventually("ack", func() bool { return h.gh.isAcked(id) })
			},
			"available everywhere at once": func(rt *rapid.T) {
				var ids []int
				for _, repository := range repositories {
					ids = append(ids, offer(rt, repository))
				}
				for _, id := range ids {
					h.eventually("ack", func() bool { return h.gh.isAcked(id) })
				}
			},
			"started": func(rt *rapid.T) {
				var waiting []string
				for _, runner := range h.engine.liveNames() {
					if _, found := jobOf[runner]; !found {
						waiting = append(waiting, runner)
					}
				}
				if len(waiting) == 0 {
					rt.Skip("no runner waits for a job")
				}
				runner := rapid.SampledFrom(waiting).Draw(rt, "runner")
				repository := repositoryOf(runner)
				requestID, ok := h.unstartedJob(repository)
				if !ok {
					rt.Skip("no acquired job waits for a runner")
				}
				jobOf[runner] = requestID
				h.deliver(repository, started(repository, requestID, runner))
			},
			"completed": func(rt *rapid.T) {
				var running []string
				for _, runner := range h.engine.liveNames() {
					if _, found := jobOf[runner]; found {
						running = append(running, runner)
					}
				}
				if len(running) == 0 {
					rt.Skip("no runner runs a job")
				}
				runner := rapid.SampledFrom(running).Draw(rt, "runner")
				repository := repositoryOf(runner)
				h.deliver(repository, completed(repository, jobOf[runner], runner, "succeeded"))
				h.slotsSettled()
			},
			"runner exits": func(rt *rapid.T) {
				live := h.engine.liveNames()
				if len(live) == 0 {
					rt.Skip("no live runner")
				}
				h.engine.crash(rapid.SampledFrom(live).Draw(rt, "runner"))
				h.slotsSettled()
			},
			"": func(rt *rapid.T) {
				requireNoViolations(rt, h.engine)
				mu.Lock()
				defer mu.Unlock()
				if len(overReported) > 0 {
					rt.Fatalf("capacity over-reported: %v", overReported)
				}
				if used, total := h.svc.slots.usage(); used > total || used < h.engine.live() {
					rt.Fatalf("slots used %d of %d with %d live runners", used, total, h.engine.live())
				}
			},
		})
		h.slotsSettled()
	})
}

// unstartedJob is an acquired job of the repository no runner has started.
func (h *harness) unstartedJob(repository string) (int64, bool) {
	jobs, err := h.store.ListJobs(context.Background(), nil, 1000)
	if err != nil {
		h.t.Fatalf("ListJobs: %v", err)
	}
	for _, job := range jobs {
		if job.Repository == repository && job.State == state.JobAcquired {
			return job.RequestID, true
		}
	}
	return 0, false
}
