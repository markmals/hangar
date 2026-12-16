package service

import (
	"context"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/state"
)

func TestStartupRemovesLeftoverRunnersAndInterruptsUnfinishedJobs(t *testing.T) {
	h := newTestHarness(t)
	h.engine.leftovers = []engine.Runner{{Name: "tangerine-0000000a"}, {Name: "tangerine-0000000b"}}
	ctx := context.Background()
	for id := range int64(3) {
		if _, err := h.store.InsertJob(ctx, state.Job{Repository: "markmals/ref", JobID: jobIDOf(id + 1), AcquiredAt: t0}); err != nil {
			t.Fatalf("InsertJob: %v", err)
		}
	}
	h.store.StartJob(ctx, "markmals/ref", jobIDOf(2), "tangerine-0000000a", "c", t0)
	h.store.FinishJob(ctx, "markmals/ref", jobIDOf(3), "succeeded", t0)

	h.start()

	removals := h.engine.removals()
	if len(removals) != 2 || removals[0] != "tangerine-0000000a" || removals[1] != "tangerine-0000000b" {
		t.Fatalf("removals = %v", removals)
	}
	for requestID, result := range map[int64]string{1: "interrupted", 2: "interrupted", 3: "succeeded"} {
		if job, _ := h.job("markmals/ref", requestID); job.State != state.JobFinished || job.Result != result {
			t.Fatalf("job %d = %s/%s", requestID, job.State, job.Result)
		}
	}
}

func TestStartupOpensSessionsForEnrolledAndDrainingRepositoriesAndRunsTheirAssignedJobs(t *testing.T) {
	h := newTestHarness(t)
	h.enrollDirectly("markmals/ref", state.Enabled)
	h.enrollDirectly("markmals/trove", state.Draining)
	h.gh.setStats("markmals/trove", 1, 0)

	h.start()

	h.waitLive("markmals/trove", 1)
	h.waitPolling("markmals/ref", 1)
	h.waitPolling("markmals/trove", 1)
	status := h.status()
	if len(status.Sessions) != 2 || status.Sessions[0].Repository != "markmals/ref" || status.Sessions[0].State != "connected" ||
		status.Sessions[1].Enrollment != "draining" {
		t.Fatalf("sessions = %+v", status.Sessions)
	}
}

func TestARepositoryEnabledWhileTheServiceStartsGetsOneSession(t *testing.T) {
	h := newTestHarness(t)
	h.images.currentGate = make(chan struct{})
	h.run()

	receipt := h.enable("markmals/ref", orion)
	close(h.images.currentGate)
	h.waitStarted()

	if len(receipt.Changes) != 3 || receipt.Changes[1].Action != "open-session" {
		t.Fatalf("enable changes = %+v", receipt.Changes)
	}
	h.waitPolling("markmals/ref", 2)
	if sessions := h.status().Sessions; len(sessions) != 1 || sessions[0].State != "connected" {
		t.Fatalf("sessions = %+v, want the one enable opened", sessions)
	}
	record, _ := h.record("markmals/ref")
	if err := h.svc.startSession(record, nil, nil); err == nil {
		t.Fatal("a second session loop started for markmals/ref")
	}
	disabled := h.disable("markmals/ref", orion)
	if disabled.Outcome != "disabled" || h.gh.openSessions("markmals/ref") != 0 {
		t.Fatalf("disable = %+v with %d sessions open", disabled, h.gh.openSessions("markmals/ref"))
	}
	if _, found := h.gh.scaleSet("markmals/ref"); found {
		t.Fatal("the scale set was not deleted")
	}
	if opened := h.gh.count("OpenSession"); opened != 1 {
		t.Fatalf("OpenSession calls = %d, want only enable's: the drain check reads fresh statistics", opened)
	}
}

func TestShutdownStopsAcquiringKeepsScaleSetsAndRemovesRunnersAfterTheGrace(t *testing.T) {
	h := newTestHarness(t, func(c *config.Config) { c.Service.StopGrace = 200 * time.Millisecond })
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]

	began := time.Now()
	if err := h.stop(); err != nil {
		t.Fatalf("Run = %v", err)
	}

	if elapsed := time.Since(began); elapsed < 200*time.Millisecond {
		t.Fatalf("shutdown took %v, less than the grace", elapsed)
	}
	removals := h.engine.removals()
	if len(removals) == 0 {
		t.Fatal("the runner was not removed")
	}
	for _, removed := range removals {
		if removed != runner {
			t.Fatalf("removals = %v", removals)
		}
	}
	if h.gh.count("Delete") != 0 {
		t.Fatal("a scale set was deleted at shutdown")
	}
	if h.gh.openSessions("markmals/ref") != 0 {
		t.Fatal("the session was left open")
	}
	h.gh.post("markmals/ref", available("markmals/ref", 2))
	h.gh.post("markmals/ref", assignment("markmals/ref", 2, 3))
	time.Sleep(20 * time.Millisecond)
	if h.gh.count("AcquireJobs") != 0 || len(h.engine.startedNames()) != 1 {
		t.Fatal("a job was acquired or a runner started after shutdown")
	}
	if record, found := h.record("markmals/ref"); !found || record.Enrollment != state.Enabled {
		t.Fatalf("record after shutdown = %+v, %v", record, found)
	}
}

func TestShutdownEndsAsSoonAsTheLastRunnerExits(t *testing.T) {
	h := newTestHarness(t, func(c *config.Config) { c.Service.StopGrace = time.Minute })
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]

	go func() {
		time.Sleep(50 * time.Millisecond)
		h.engine.crash(runner)
	}()
	began := time.Now()
	h.stop()

	if elapsed := time.Since(began); elapsed > 10*time.Second {
		t.Fatalf("shutdown waited %v after the last runner exited", elapsed)
	}
}

func TestSessionConflictIsReportedAndTheOtherSessionIsNeverTakenOver(t *testing.T) {
	h := newTestHarness(t)
	h.enrollDirectly("markmals/ref", state.Enabled)
	h.gh.openErr["markmals/ref"] = failure.New(failure.Conflict, "another process holds the session")

	h.start()

	h.eventually("the session reports the conflict", func() bool {
		sessions := h.status().Sessions
		return len(sessions) == 1 && sessions[0].State == "conflict"
	})
	session := h.status().Sessions[0]
	if session.LastError == nil || *session.LastError == "" {
		t.Fatalf("session = %+v", session)
	}
	if h.gh.count("Close") != 0 || h.gh.count("Delete") != 0 {
		t.Fatalf("the other session or the scale set was deleted: %+v", h.gh.mutations())
	}
}

func TestADroppedSessionIsReopened(t *testing.T) {
	h := newTestHarness(t)
	h.svc.firstBackoff = time.Millisecond
	h.svc.maxBackoff = 10 * time.Millisecond
	h.start()
	h.enable("markmals/ref", orion)
	h.waitPolling("markmals/ref", 2)

	h.gh.mu.Lock()
	h.gh.openErr["markmals/ref"] = failure.New(failure.Unavailable, "GitHub did not answer")
	h.gh.mu.Unlock()
	h.gh.queue("markmals/ref") <- dropSession

	h.eventually("the session backs off", func() bool {
		sessions := h.status().Sessions
		return len(sessions) == 1 && sessions[0].State == "backing-off"
	})
	h.gh.mu.Lock()
	delete(h.gh.openErr, "markmals/ref")
	h.gh.mu.Unlock()
	h.eventually("the session reconnects", func() bool {
		sessions := h.status().Sessions
		return len(sessions) == 1 && sessions[0].State == "connected"
	})
}
