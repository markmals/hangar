package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/state"
)

func TestAcquiredJobGetsOneRunnerWithTheCurrentImageAndPoolLimits(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", available("markmals/ref", 7))

	names := h.engine.liveNames()
	if len(names) != 1 {
		t.Fatalf("live runners = %v", names)
	}
	spec := h.engine.spec(names[0])
	if len(spec.Name) != len("tangerine-")+8 || spec.Name[:10] != "tangerine-" {
		t.Fatalf("runner name = %q", spec.Name)
	}
	jit := h.gh.callsOf("JITConfig")
	if len(jit) != 1 || jit[0].Detail != spec.Name || spec.JITConfig != "jit-secret-"+spec.Name {
		t.Fatalf("JITConfig calls = %+v, spec JIT %q", jit, spec.JITConfig)
	}
	want := engine.Limits{MemoryBytes: 6 << 30, CPUs: 10, Processes: 4096}
	if spec.Image != "hangar-runner:2.330.0" || spec.Limits != want || spec.Network != "hangar-runners" {
		t.Fatalf("spec = %+v", spec)
	}
	if spec.Labels[engine.LabelRepository] != "markmals/ref" || spec.Labels[labelRequestID] != "7" {
		t.Fatalf("labels = %v", spec.Labels)
	}
	job, found := h.job("markmals/ref", 7)
	if !found || job.State != state.JobAcquired || job.Workflow != "CI" || job.Name != "Check" || job.RunID != 2025 {
		t.Fatalf("job = %+v", job)
	}
}

func TestJobStartedAndCompletedAreRecordedAndCompletionRemovesTheRunner(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1))
	runner := h.engine.liveNames()[0]

	h.clock.Advance(time.Minute)
	h.deliver("markmals/ref", started("markmals/ref", 1, runner))
	job, _ := h.job("markmals/ref", 1)
	if job.State != state.JobRunning || job.Runner != runner || job.Container != h.engine.containerID(runner) || !job.StartedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("job after JobStarted = %+v", job)
	}

	h.clock.Advance(2 * time.Minute)
	h.deliver("markmals/ref", completed("markmals/ref", 1, runner, "succeeded"))
	job, _ = h.job("markmals/ref", 1)
	if job.State != state.JobFinished || job.Result != "succeeded" || !job.FinishedAt.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("job after JobCompleted = %+v", job)
	}
	if removals := h.engine.removals(); len(removals) == 0 || removals[0] != runner {
		t.Fatalf("removals = %v", removals)
	}
	h.slotsSettled()
	if used, _ := h.svc.slots.usage(); used != 0 {
		t.Fatalf("slots used = %d", used)
	}
}

func TestRedeliveredMessagesAreNoOps(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	offer := available("markmals/ref", 1)
	h.deliver("markmals/ref", offer)
	runner := h.engine.liveNames()[0]

	h.gh.redeliver("markmals/ref", offer)
	start := started("markmals/ref", 1, runner)
	h.deliver("markmals/ref", start)
	h.gh.redeliver("markmals/ref", start)
	finish := completed("markmals/ref", 1, runner, "succeeded")
	h.deliver("markmals/ref", finish)
	finish.JobCompletedMessages[0].Result = "failed"
	h.gh.redeliver("markmals/ref", finish)
	h.waitPolling("markmals/ref", 2)

	if h.gh.count("AcquireJobs") != 1 || len(h.engine.startedNames()) != 1 {
		t.Fatalf("AcquireJobs = %d, runners started %v", h.gh.count("AcquireJobs"), h.engine.startedNames())
	}
	if job, _ := h.job("markmals/ref", 1); job.Result != "succeeded" {
		t.Fatalf("job = %+v", job)
	}
	h.slotsSettled()
}

func TestRunnerExitReleasesItsSlot(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1, 2))
	h.waitPolling("markmals/ref", 0)

	h.engine.crash(h.engine.liveNames()[0])

	h.waitPolling("markmals/ref", 1)
	h.slotsSettled()
}

func TestARunnerPastTheJobTimeLimitIsRemoved(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1))
	runner := h.engine.liveNames()[0]
	h.deliver("markmals/ref", started("markmals/ref", 1, runner))

	h.clock.Advance(6*time.Hour - time.Second)
	h.svc.sweepRunners(context.Background())
	if h.engine.live() != 1 {
		t.Fatal("a runner inside the time limit was removed")
	}

	h.clock.Advance(time.Second)
	h.svc.sweepRunners(context.Background())
	if h.engine.live() != 0 {
		t.Fatal("a runner at the time limit was not removed")
	}
	h.slotsSettled()
}

func TestAnIdleSurplusRunnerIsRemovedOnlyWhenNoJobWaits(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	waiting := available("markmals/ref", 1, 2)
	waiting.Statistics = &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 2, TotalRunningJobs: 1}
	h.deliver("markmals/ref", waiting)
	runners := h.engine.liveNames()
	h.deliver("markmals/ref", started("markmals/ref", 1, runners[0]))

	h.clock.Advance(16 * time.Minute)
	h.svc.sweepRunners(context.Background())
	if h.engine.live() != 2 {
		t.Fatal("an idle runner was removed while a job waited")
	}

	h.deliver("markmals/ref", &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 1, TotalRunningJobs: 1}})
	h.svc.sweepRunners(context.Background())

	if live := h.engine.liveNames(); len(live) != 1 || live[0] != runners[0] {
		t.Fatalf("live runners = %v, want only the busy %s", live, runners[0])
	}
	h.slotsSettled()
}

func TestAWorkflowWithoutAKnownNameIsRecordedByItsPath(t *testing.T) {
	h := newTestHarness(t)
	delete(h.gh.names, "markmals/ref:.github/workflows/ci.yml")
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", available("markmals/ref", 1))

	if job, _ := h.job("markmals/ref", 1); job.Workflow != ".github/workflows/ci.yml" {
		t.Fatalf("workflow = %q", job.Workflow)
	}
}

func TestARunnerThatFailsToStartReleasesItsSlot(t *testing.T) {
	h := newTestHarness(t)
	h.engine.startErr = errStartRefused
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", available("markmals/ref", 1))

	if used, _ := h.svc.slots.usage(); used != 0 {
		t.Fatalf("slots used = %d", used)
	}
	status := h.status()
	if len(status.Events) == 0 || status.Events[0].Kind != "error" {
		t.Fatalf("events = %+v", status.Events)
	}
	for _, event := range status.Events {
		if strings.Contains(event.Message, "jit-secret") {
			t.Fatalf("event carries the JIT configuration: %q", event.Message)
		}
	}
}

var errStartRefused = &startError{}

type startError struct{}

func (*startError) Error() string { return "docker refused to start the container" }
