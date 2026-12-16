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
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	h.waitLive("markmals/ref", 1)
	if checks() != before+1 {
		t.Fatalf("GetRepository calls = %d, want %d", checks(), before+1)
	}

	h.clock.Advance(60 * time.Second)
	h.deliver("markmals/ref", assignment("markmals/ref", 2, 2))
	h.waitLive("markmals/ref", 2)
	if checks() != before+1 {
		t.Fatalf("a 60-second-old answer was not reused: %d calls", checks())
	}

	h.clock.Advance(time.Second)
	h.deliver("markmals/ref", assignment("markmals/ref", 3, 3))
	h.waitLive("markmals/ref", 3)
	if checks() != before+2 {
		t.Fatalf("a 61-second-old answer was reused: %d calls", checks())
	}
}

func TestPrivacyIsConfirmedAgainBeforeARunnerStartsOnceTheAnswerAged(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	if private, err := h.svc.confirmPrivate(context.Background(), "markmals/ref"); !private || err != nil {
		t.Fatalf("confirmPrivate = %v, %v", private, err)
	}
	h.clock.Advance(59 * time.Second)
	h.gh.mu.Lock()
	h.gh.onJIT = func(repository string) {
		h.clock.Advance(2 * time.Second)
		h.gh.setVisibility(repository, "public")
	}
	h.gh.mu.Unlock()

	id := h.gh.post("markmals/ref", assignment("markmals/ref", 1, 1))

	h.eventually("the assignment is handled", func() bool {
		_, recorded := h.record("markmals/ref")
		return h.gh.isAcked(id) || !recorded
	})
	if started := h.engine.startedNames(); len(started) != 0 {
		t.Fatalf("runners started = %v for a repository public by the time its runner started", started)
	}
	h.eventually("the repository is disabled", func() bool {
		_, recorded := h.record("markmals/ref")
		return !recorded
	})
	if status := h.status(); len(status.Events) == 0 || status.Events[0].Kind != "privacy" {
		t.Fatalf("events = %+v", status.Events)
	}
	h.slotsSettled()
	if used, _ := h.svc.slots.usage(); used != 0 {
		t.Fatalf("slots used = %d", used)
	}
}

// failPrivacyCheckAtStart ages the privacy answer while a runner's
// configuration is generated and makes GitHub fail the check before the
// runner's start: once, or every time when persistent.
func (h *harness) failPrivacyCheckAtStart(persistent bool) {
	h.gh.mu.Lock()
	defer h.gh.mu.Unlock()
	h.gh.onJIT = func(repository string) {
		h.clock.Advance(privacyMaxAge + time.Second)
		h.gh.mu.Lock()
		defer h.gh.mu.Unlock()
		failures := h.gh.repoErrOnce
		if persistent {
			failures = h.gh.repoErr
		}
		failures[repository] = failure.New(failure.Unavailable, "GitHub did not answer")
	}
}

func TestARunnerWhosePrivacyCheckFailsStartsWhenTheCheckIsRetried(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.failPrivacyCheckAtStart(false)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))

	h.settle("markmals/ref")

	h.waitLive("markmals/ref", 1)
	h.settle("markmals/ref")
	if started := h.engine.startedNames(); len(started) != 1 {
		t.Fatalf("runners started = %v, want one", started)
	}
	if jit := h.gh.count("JITConfig"); jit != 1 {
		t.Fatalf("JITConfig calls = %d, want the first configuration reused", jit)
	}
	h.slotsSettled()
	if used, _ := h.svc.slots.usage(); used != 1 {
		t.Fatalf("slots used = %d with one live runner", used)
	}
}

func TestARunnerThatCannotBeConfirmedPrivateForTenMinutesIsDropped(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.failPrivacyCheckAtStart(true)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	h.settle("markmals/ref")
	if used, _ := h.svc.slots.usage(); used != 1 {
		t.Fatalf("slots used = %d, want the waiting runner's", used)
	}

	h.clock.Advance(queuedRunnerMaxAge + time.Second)
	h.settle("markmals/ref")

	h.eventually("the waiting runner gives its slot back", func() bool {
		used, _ := h.svc.slots.usage()
		return used == 0
	})
	if started := h.engine.startedNames(); len(started) != 0 {
		t.Fatalf("runners started = %v", started)
	}
	if names := h.svc.runners.names(); len(names) != 0 {
		t.Fatalf("runners = %v", names)
	}
	if status := h.status(); len(status.Events) == 0 || status.Events[0].Kind != "error" {
		t.Fatalf("events = %+v", status.Events)
	}
}

func TestAPendingOfferOfARepositoryFoundPublicGetsNoRunner(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1, 2))
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]
	h.clock.Advance(privacyMaxAge + time.Second)
	h.gh.setVisibility("markmals/ref", "public")

	h.gh.post("markmals/ref", withStats(completed("markmals/ref", 1, runner, "succeeded"), 0, 0))

	h.eventually("the repository is disabled", func() bool {
		_, recorded := h.record("markmals/ref")
		return !recorded
	})
	if acquired, started := h.gh.count("AcquireJobs"), h.engine.startedNames(); acquired != 1 || len(started) != 1 {
		t.Fatalf("AcquireJobs = %d, runners started %v; the pending offer of a public repository was taken", acquired, started)
	}
	if _, found := h.job("markmals/ref", 2); found {
		t.Fatal("the pending offer of a public repository was recorded")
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
	h.deliver("markmals/trove", assignment("markmals/trove", 1, 1))
	h.waitLive("markmals/trove", 1)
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
