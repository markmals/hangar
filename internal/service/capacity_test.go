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

	// A freed slot lets a later JobAvailable be acquired.
	h.engine.crash(h.engine.liveNames()[0])
	h.waitPolling("markmals/trove", 1)
	h.deliver("markmals/trove", available("markmals/trove", 9))
	if _, found := h.job("markmals/trove", 9); !found {
		t.Fatal("the job offered after the slot freed was not acquired")
	}
	if live := h.engine.live(); live != 1 {
		t.Fatalf("live runners = %d", live)
	}
	requireNoViolations(t, h.engine)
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

	h.waitPolling("markmals/ref", 2)
	if status := h.status(); status.Image == nil || status.Image.RunnerVersion != "2.330.0" {
		t.Fatalf("status image = %+v", status.Image)
	}
}
