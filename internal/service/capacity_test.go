package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/engine"
)

func oneSlot(c *config.Config) { c.Pool.Slots = 1 }

func TestJobsBeyondTheFreeSlotsAreNotAcquired(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", available("markmals/ref", 1, 2, 3))

	acquisitions := h.gh.callsOf("AcquireJobs")
	if len(acquisitions) != 1 || acquisitions[0].Detail != "[1 2]" {
		t.Fatalf("AcquireJobs = %+v", acquisitions)
	}
	if live := h.engine.live(); live != 2 {
		t.Fatalf("live runners = %d", live)
	}
	if _, found := h.job("markmals/ref", 3); found {
		t.Fatal("job 3 was recorded as acquired")
	}
	requireNoViolations(t, h.engine)
}

func TestJobsGitHubDoesNotGrantReleaseTheirSlots(t *testing.T) {
	h := newTestHarness(t)
	h.gh.acquire = func(repository string, ids []int64) []int64 { return ids[:1] }
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", available("markmals/ref", 1, 2))

	if live := h.engine.live(); live != 1 {
		t.Fatalf("live runners = %d", live)
	}
	h.slotsSettled()
	h.waitPolling("markmals/ref", 1)
}

func TestPollsReportFreeSlotsAndAreInterruptedWhenTheSlotsFill(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	for _, repository := range []string{"markmals/ref", "markmals/trove", "markmals/boxie"} {
		h.enable(repository, orion)
		h.waitPolling(repository, 1)
	}

	h.deliver("markmals/ref", available("markmals/ref", 1))

	for _, repository := range []string{"markmals/trove", "markmals/boxie"} {
		h.waitPolling(repository, 0)
		interrupted := false
		for _, p := range h.gh.pollsOf(repository) {
			interrupted = interrupted || (p.Capacity == 1 && p.Interrupted)
		}
		if !interrupted {
			t.Fatalf("%s's poll with capacity 1 was not interrupted: %+v", repository, h.gh.pollsOf(repository))
		}
	}
	h.waitPolling("markmals/ref", 0)

	// A job offered on a stale poll still gets no runner.
	h.deliver("markmals/trove", available("markmals/trove", 9))
	if live := h.engine.live(); live != 1 {
		t.Fatalf("live runners = %d", live)
	}
	if _, found := h.job("markmals/trove", 9); found {
		t.Fatal("a job beyond the free slots was acquired")
	}

	// A freed slot lets the job offered on the stale poll be acquired.
	h.engine.crash(h.engine.liveNames()[0])
	h.waitRunnerFor("markmals/trove", 9)
	if live := h.engine.live(); live != 1 {
		t.Fatalf("live runners = %d", live)
	}
	requireNoViolations(t, h.engine)
}

// waitRunnerFor waits until a live runner was started for the job.
func (h *harness) waitRunnerFor(repository string, requestID int64) {
	h.t.Helper()
	h.eventually(fmt.Sprintf("job %d of %s gets a runner", requestID, repository), func() bool {
		for _, name := range h.engine.liveNames() {
			labels := h.engine.spec(name).Labels
			if labels[engine.LabelRepository] == repository && labels[labelRequestID] == fmt.Sprint(requestID) {
				return true
			}
		}
		return false
	})
}

func TestOffersBeyondTheFreeSlotsAreAcquiredOldestFirstAsSlotsFree(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1, 2))
	h.deliver("markmals/ref", available("markmals/ref", 3, 2))

	h.engine.crash(h.engine.liveNames()[0])
	h.waitRunnerFor("markmals/ref", 2)
	h.engine.crash(h.engine.liveNames()[0])
	h.waitRunnerFor("markmals/ref", 3)

	acquisitions := h.gh.callsOf("AcquireJobs")
	if len(acquisitions) != 3 || acquisitions[1].Detail != "[2]" || acquisitions[2].Detail != "[3]" {
		t.Fatalf("AcquireJobs = %+v", acquisitions)
	}
	requireNoViolations(t, h.engine)
}

func TestPendingOffersOfCompletedOrStaleJobsAreDropped(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1, 2, 3))
	h.clock.Advance(5 * time.Minute)
	h.deliver("markmals/ref", available("markmals/ref", 4))
	h.deliver("markmals/ref", completed("markmals/ref", 2, "", "canceled"))
	h.clock.Advance(5*time.Minute + time.Second)

	h.engine.crash(h.engine.liveNames()[0])

	h.waitRunnerFor("markmals/ref", 4)
	acquisitions := h.gh.callsOf("AcquireJobs")
	if len(acquisitions) != 2 || acquisitions[1].Detail != "[4]" {
		t.Fatalf("AcquireJobs = %+v, want the canceled job 2 and the 10-minute-old job 3 dropped", acquisitions)
	}
}

func TestAPendingOfferGitHubNoLongerGrantsIsDropped(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1, 2))
	h.gh.mu.Lock()
	h.gh.acquire = func(repository string, ids []int64) []int64 { return nil }
	h.gh.mu.Unlock()

	h.engine.crash(h.engine.liveNames()[0])
	h.eventually("the pending offer is tried", func() bool { return h.gh.count("AcquireJobs") == 2 })
	h.deliver("markmals/ref", &scaleset.RunnerScaleSetMessage{})

	if count := h.gh.count("AcquireJobs"); count != 2 {
		t.Fatalf("AcquireJobs = %d, want the offer GitHub did not grant tried once", count)
	}
	if _, found := h.job("markmals/ref", 2); found {
		t.Fatal("a job GitHub did not grant was recorded")
	}
	h.slotsSettled()
	h.waitPolling("markmals/ref", 1)
}

func TestCapacityIsZeroWithoutARunnerImageUntilStartupBuildsOne(t *testing.T) {
	h := newTestHarness(t)
	h.images.current = nil
	h.images.gate = make(chan struct{})
	h.start()
	h.enable("markmals/ref", orion)

	h.waitPolling("markmals/ref", 0)
	h.eventually("startup builds the missing image", func() bool { return h.images.buildCount() == 1 })
	h.deliver("markmals/ref", available("markmals/ref", 1))
	if h.engine.live() != 0 || h.gh.count("AcquireJobs") != 0 {
		t.Fatal("a job was acquired without a runner image")
	}

	close(h.images.gate)

	h.waitRunnerFor("markmals/ref", 1)
	h.waitPolling("markmals/ref", 1)
	if status := h.status(); status.Image == nil || status.Image.RunnerVersion != "2.330.0" {
		t.Fatalf("status image = %+v", status.Image)
	}
}
