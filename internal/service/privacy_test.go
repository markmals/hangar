package service

import (
	"context"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/state"
)

func TestPrivacyAnswerIsReusedForAtMostSixtySeconds(t *testing.T) {
	h := newTestHarness(t, func(c *config.Config) { c.Pool.Slots = 3 })
	h.start()
	h.enable("markmals/ref", orion)
	checks := func() int { return len(h.gh.callsOf("GetRepository")) }

	before := checks()
	h.deliver("markmals/ref", available("markmals/ref", 1))
	if checks() != before+1 {
		t.Fatalf("GetRepository calls = %d, want %d", checks(), before+1)
	}

	h.clock.Advance(60 * time.Second)
	h.deliver("markmals/ref", available("markmals/ref", 2))
	if checks() != before+1 {
		t.Fatalf("a 60-second-old answer was not reused: %d calls", checks())
	}

	h.clock.Advance(time.Second)
	h.deliver("markmals/ref", available("markmals/ref", 3))
	if checks() != before+2 {
		t.Fatalf("a 61-second-old answer was reused: %d calls", checks())
	}
	if live := h.engine.live(); live != 3 {
		t.Fatalf("live runners = %d", live)
	}
}

func TestARepositoryFoundPublicIsDisabledAtOnceAndItsJobGetsNoRunner(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.enable("markmals/trove", orion)
	h.gh.setVisibility("markmals/ref", "public")

	h.gh.post("markmals/ref", available("markmals/ref", 1))

	h.eventually("the repository is disabled", func() bool {
		_, recorded := h.record("markmals/ref")
		_, scaleSet := h.gh.scaleSet("markmals/ref")
		return !recorded && !scaleSet
	})
	if _, found := h.gh.variable("markmals/ref"); found {
		t.Fatal("variable still set")
	}
	if h.gh.count("AcquireJobs") != 0 || h.engine.live() != 0 {
		t.Fatal("the public repository's job was acquired")
	}
	if h.gh.openSessions("markmals/ref") != 0 {
		t.Fatal("the public repository's session is still open")
	}
	status := h.status()
	if len(status.Events) == 0 || status.Events[0].Kind != "privacy" || status.Events[0].Repository == nil || *status.Events[0].Repository != "markmals/ref" {
		t.Fatalf("events = %+v", status.Events)
	}
	for _, session := range status.Sessions {
		if session.Repository == "markmals/ref" {
			t.Fatalf("sessions still list the public repository: %+v", status.Sessions)
		}
	}
	changes, _ := h.store.Changes(context.Background())
	if len(changes) < 2 || changes[len(changes)-1].Action != "delete-scale-set" {
		t.Fatalf("changes = %+v", changes)
	}
	// The other repository keeps its runners.
	h.deliver("markmals/trove", available("markmals/trove", 1))
	if h.engine.live() != 1 {
		t.Fatal("the private repository's job got no runner")
	}
}

func TestAPublicRepositoryWhoseScaleSetCannotBeDeletedIsLeftDrainingAndFinishedLater(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.gh.mu.Lock()
	h.gh.deleteErr["markmals/ref"] = failure.New(failure.Unavailable, "GitHub did not answer")
	h.gh.mu.Unlock()
	h.gh.setVisibility("markmals/ref", "public")

	h.gh.post("markmals/ref", available("markmals/ref", 1))

	h.eventually("the repository is left draining", func() bool {
		record, found := h.record("markmals/ref")
		return found && record.Enrollment == state.Draining
	})
	if h.gh.count("AcquireJobs") != 0 || h.engine.live() != 0 {
		t.Fatal("the public repository's job was acquired")
	}
	h.gh.mu.Lock()
	delete(h.gh.deleteErr, "markmals/ref")
	h.gh.mu.Unlock()

	h.svc.checkDrains(context.Background())

	if _, found := h.gh.scaleSet("markmals/ref"); found {
		t.Fatal("the public repository's scale set was not deleted")
	}
	if _, found := h.record("markmals/ref"); found {
		t.Fatal("the public repository is still recorded")
	}
}
