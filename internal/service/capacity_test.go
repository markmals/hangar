package service

import (
	"testing"

	"github.com/markmals/hangar/internal/config"
)

func oneSlot(c *config.Config) { c.Pool.Slots = 1 }

func TestJobsBeyondTheFreeSlotsAreNotAcquired(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", available("markmals/ref", 1, 2, 3))
	h.deliver("markmals/ref", assignment("markmals/ref", 2, 1, 2))
	h.waitLive("markmals/ref", 2)
	h.settle("markmals/ref")

	acquisitions := h.gh.callsOf("AcquireJobs")
	if len(acquisitions) != 1 || acquisitions[0].Detail != "[1 2]" {
		t.Fatalf("AcquireJobs = %+v", acquisitions)
	}
	if _, found := h.job("markmals/ref", 3); found {
		t.Fatal("job 3 was recorded as acquired")
	}
	requireNoViolations(t, h.engine)
}

func TestJobsGitHubDoesNotGrantAreNotRecorded(t *testing.T) {
	h := newTestHarness(t)
	h.gh.acquire = func(repository string, ids []int64) []int64 { return ids[:1] }
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", available("markmals/ref", 1, 2))
	h.settle("markmals/ref")

	if _, found := h.job("markmals/ref", 2); found || h.gh.count("AcquireJobs") != 1 {
		t.Fatalf("job 2 recorded %v, AcquireJobs calls %d", found, h.gh.count("AcquireJobs"))
	}
	if _, found := h.job("markmals/ref", 1); !found {
		t.Fatal("the granted job was not recorded")
	}
	h.waitPolling("markmals/ref", 1)
}

func TestPollsReportFreeSlotsAndAreInterruptedWhenTheSlotsFill(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	for _, repository := range []string{"markmals/ref", "markmals/trove", "markmals/boxie"} {
		h.enable(repository, orion)
		h.waitPolling(repository, 1)
	}

	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]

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

	// A job offered on a stale poll is not acquired while no slot is free.
	h.deliver("markmals/trove", available("markmals/trove", 9))
	if _, found := h.job("markmals/trove", 9); found {
		t.Fatal("a job beyond the free slots was acquired")
	}

	// A freed slot lets the job offered on the stale poll be acquired, and
	// its runner start once GitHub counts it assigned.
	h.deliver("markmals/ref", withStats(completed("markmals/ref", 1, runner, "succeeded"), 0, 0))
	h.eventually("job 9 is acquired", func() bool {
		_, found := h.job("markmals/trove", 9)
		return found
	})
	h.deliver("markmals/trove", assignment("markmals/trove", 1, 9))
	h.waitLive("markmals/trove", 1)
	if live := h.engine.live(); live != 1 {
		t.Fatalf("live runners = %d", live)
	}
	requireNoViolations(t, h.engine)
}

func TestAFreedSlotStartsTheNextRunnerForWhicheverSessionStillNeedsOne(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	for _, repository := range []string{"markmals/ref", "markmals/trove", "markmals/boxie"} {
		h.enable(repository, orion)
	}
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]
	h.deliver("markmals/trove", assignment("markmals/trove", 1, 5))
	h.settle("markmals/trove")
	if live := h.liveFor("markmals/trove"); len(live) != 0 {
		t.Fatalf("trove's runners = %v with no slot free", live)
	}

	h.deliver("markmals/ref", withStats(completed("markmals/ref", 1, runner, "succeeded"), 0, 0))

	h.waitLive("markmals/trove", 1)
	h.settle("markmals/ref")
	h.settle("markmals/boxie")
	if live := h.engine.live(); live != 1 {
		t.Fatalf("live runners = %d", live)
	}
	requireNoViolations(t, h.engine)
}

func TestOffersBeyondTheFreeSlotsAreAcquiredOldestFirstAsSlotsFree(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1, 2))
	h.deliver("markmals/ref", available("markmals/ref", 3, 2))

	for i, requestID := range []int64{1, 2} {
		h.deliver("markmals/ref", assignment("markmals/ref", 1, requestID))
		runner := h.waitLive("markmals/ref", 1)[0]
		h.deliver("markmals/ref", withStats(completed("markmals/ref", requestID, runner, "succeeded"), 0, 0))
		h.eventually("the next pending offer is acquired", func() bool { return h.gh.count("AcquireJobs") == i+2 })
	}

	acquisitions := h.gh.callsOf("AcquireJobs")
	if len(acquisitions) != 3 || acquisitions[0].Detail != "[1]" || acquisitions[1].Detail != "[2]" || acquisitions[2].Detail != "[3]" {
		t.Fatalf("AcquireJobs = %+v", acquisitions)
	}
	requireNoViolations(t, h.engine)
}

func TestPendingOffersOfCompletedOrStaleJobsAreDropped(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1, 3))
	h.clock.Advance(pendingOfferMaxAge / 2)
	h.deliver("markmals/ref", available("markmals/ref", 2, 4))
	h.deliver("markmals/ref", withoutRequestIDs(completed("markmals/ref", 2, "", "canceled")))
	h.clock.Advance(pendingOfferMaxAge/2 + 1)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]

	h.deliver("markmals/ref", withStats(completed("markmals/ref", 1, runner, "succeeded"), 0, 0))

	h.eventually("a pending offer is acquired", func() bool { return h.gh.count("AcquireJobs") == 2 })
	h.settle("markmals/ref")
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
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]

	h.deliver("markmals/ref", withStats(completed("markmals/ref", 1, runner, "succeeded"), 0, 0))
	h.eventually("the pending offer is tried", func() bool { return h.gh.count("AcquireJobs") == 2 })
	h.settle("markmals/ref")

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
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 2))
	if h.engine.live() != 0 || h.gh.count("AcquireJobs") != 0 {
		t.Fatal("a job was acquired or a runner started without a runner image")
	}

	close(h.images.gate)

	h.waitLive("markmals/ref", 1)
	h.eventually("the offered job is acquired", func() bool { return h.gh.count("AcquireJobs") == 1 })
	h.waitPolling("markmals/ref", 0)
	if status := h.status(); status.Image == nil || status.Image.RunnerVersion != "2.330.0" {
		t.Fatalf("status image = %+v", status.Image)
	}
}
