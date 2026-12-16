package service

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/state"
)

// report has GitHub count the scale set's jobs, in its statistics and in a
// message to the session.
func (h *harness) report(repository string, assigned, running int) {
	h.t.Helper()
	h.gh.setStats(repository, assigned, running)
	h.deliver(repository, statistics(assigned, running))
}

// settle delivers an empty message, so the session has finished the pass
// that followed every message before it.
func (h *harness) settle(repository string) {
	h.t.Helper()
	h.deliver(repository, available(repository))
}

func TestAnAssignedJobGetsOneRunnerWithTheCurrentImageAndPoolLimits(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", assignment("markmals/ref", 1, 7))

	name := h.waitLive("markmals/ref", 1)[0]
	spec := h.engine.spec(name)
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
	if len(spec.Labels) != 1 || spec.Labels[engine.LabelRepository] != "markmals/ref" {
		t.Fatalf("labels = %v", spec.Labels)
	}
	job, found := h.job("markmals/ref", 7)
	if !found || job.State != state.JobAcquired || job.Workflow != "CI" || job.Name != "Check" || job.RunID != 2025 {
		t.Fatalf("job = %+v", job)
	}
}

// The service on tangerine saw GitHub assign two jobs straight to the scale
// set, with no JobAvailable offer, and started no runner for them.
func TestJobsGitHubAssignsWithoutAnOfferGetRunners(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.waitPolling("markmals/ref", 2)

	h.deliver("markmals/ref", assignment("markmals/ref", 2, 1, 2))

	h.waitLive("markmals/ref", 2)
	if h.gh.count("AcquireJobs") != 0 {
		t.Fatalf("AcquireJobs calls = %d for jobs GitHub assigned", h.gh.count("AcquireJobs"))
	}
	for _, requestID := range []int64{1, 2} {
		if job, found := h.job("markmals/ref", requestID); !found || job.State != state.JobAcquired {
			t.Fatalf("job %d = %+v, %v", requestID, job, found)
		}
	}
	h.waitPolling("markmals/ref", 0)
}

func TestASessionThatOpensWithAssignedJobsStartsTheirRunners(t *testing.T) {
	h := newTestHarness(t)
	h.gh.setStats("markmals/ref", 1, 0)
	h.start()

	h.enable("markmals/ref", orion)

	h.waitLive("markmals/ref", 1)
	h.waitPolling("markmals/ref", 1)
}

func TestAnAcquiredJobGetsItsRunnerOnceGitHubCountsItAssigned(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	offer := available("markmals/ref", 7)

	h.deliver("markmals/ref", offer)
	h.gh.redeliver("markmals/ref", offer)
	h.settle("markmals/ref")

	if acquisitions := h.gh.callsOf("AcquireJobs"); len(acquisitions) != 1 || acquisitions[0].Detail != "[7]" {
		t.Fatalf("AcquireJobs = %+v", acquisitions)
	}
	if job, found := h.job("markmals/ref", 7); !found || job.State != state.JobAcquired || job.Workflow != "CI" {
		t.Fatalf("job = %+v, %v", job, found)
	}
	if started := h.engine.startedNames(); len(started) != 0 {
		t.Fatalf("runners started = %v before GitHub counted the job assigned", started)
	}

	h.deliver("markmals/ref", assignment("markmals/ref", 1, 7))

	h.waitLive("markmals/ref", 1)
	if jobs := h.jobs(); len(jobs) != 1 {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestJobStartedAndCompletedAreRecordedAndCompletionRemovesTheRunner(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]

	h.clock.Advance(time.Minute)
	h.deliver("markmals/ref", withStats(started("markmals/ref", 1, runner), 1, 1))
	job, _ := h.job("markmals/ref", 1)
	if job.State != state.JobRunning || job.Runner != runner || job.Container != h.engine.containerID(runner) || !job.StartedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("job after JobStarted = %+v", job)
	}

	h.clock.Advance(2 * time.Minute)
	h.deliver("markmals/ref", withStats(completed("markmals/ref", 1, runner, "succeeded"), 0, 0))
	job, _ = h.job("markmals/ref", 1)
	if job.State != state.JobFinished || job.Result != "succeeded" || !job.FinishedAt.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("job after JobCompleted = %+v", job)
	}
	if removals := h.engine.removals(); len(removals) == 0 || removals[0] != runner {
		t.Fatalf("removals = %v", removals)
	}
	h.slotsSettled()
	h.settle("markmals/ref")
	if used, _ := h.svc.slots.usage(); used != 0 || len(h.engine.startedNames()) != 1 {
		t.Fatalf("slots used = %d, runners started %v", used, h.engine.startedNames())
	}
}

func TestJobMessagesForARequestWithNoRecordCreateIt(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", started("markmals/ref", 5, "tangerine-0000000e"))
	h.deliver("markmals/ref", completed("markmals/ref", 6, "tangerine-0000000f", "canceled"))

	if job, found := h.job("markmals/ref", 5); !found || job.State != state.JobRunning || job.Runner != "tangerine-0000000e" || job.Workflow != "CI" {
		t.Fatalf("job 5 = %+v, %v", job, found)
	}
	if job, found := h.job("markmals/ref", 6); !found || job.State != state.JobFinished || job.Result != "canceled" || job.Workflow != "CI" {
		t.Fatalf("job 6 = %+v, %v", job, found)
	}
}

// GitHub sends request ID 0 in every message of a job it assigns without an
// offer; only the job ID tells two such jobs apart.
func TestJobsWithoutRequestIDsEachKeepTheirOwnHistory(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", withoutRequestIDs(assignment("markmals/ref", 2, 1, 2)))
	runners := h.waitLive("markmals/ref", 2)

	h.clock.Advance(time.Minute)
	h.deliver("markmals/ref", withoutRequestIDs(withStats(started("markmals/ref", 1, runners[0]), 2, 1)))
	h.clock.Advance(time.Minute)
	h.deliver("markmals/ref", withoutRequestIDs(withStats(started("markmals/ref", 2, runners[1]), 2, 2)))
	h.clock.Advance(time.Minute)
	h.deliver("markmals/ref", withoutRequestIDs(withStats(completed("markmals/ref", 2, runners[1], "failed"), 1, 1)))
	h.clock.Advance(time.Minute)
	h.deliver("markmals/ref", withoutRequestIDs(withStats(completed("markmals/ref", 1, runners[0], "succeeded"), 0, 0)))

	if jobs := h.jobs(); len(jobs) != 2 {
		t.Fatalf("jobs = %+v, want one per job", jobs)
	}
	want := map[int64]state.Job{
		1: {Runner: runners[0], Result: "succeeded", StartedAt: t0.Add(time.Minute), FinishedAt: t0.Add(4 * time.Minute)},
		2: {Runner: runners[1], Result: "failed", StartedAt: t0.Add(2 * time.Minute), FinishedAt: t0.Add(3 * time.Minute)},
	}
	for requestID, expected := range want {
		job, found := h.job("markmals/ref", requestID)
		if !found || job.State != state.JobFinished || job.Runner != expected.Runner || job.Result != expected.Result ||
			!job.StartedAt.Equal(expected.StartedAt) || !job.FinishedAt.Equal(expected.FinishedAt) {
			t.Fatalf("%s = %+v, %v; want runner %s, %s, started %v, finished %v", jobIDOf(requestID), job, found,
				expected.Runner, expected.Result, expected.StartedAt, expected.FinishedAt)
		}
	}
	h.slotsSettled()
}

// GitHub delivers a job's started message late, often with its completion, so
// its own times say when the job ran.
func TestAJobsTimesComeFromGitHubWhenItGivesThem(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", withoutRequestIDs(assignment("markmals/ref", 1, 1)))
	runner := h.waitLive("markmals/ref", 1)[0]

	h.clock.Advance(5 * time.Minute)
	ran := started("markmals/ref", 1, runner)
	ran.JobStartedMessages[0].RunnerAssignTime = t0.Add(10 * time.Second)
	done := completed("markmals/ref", 1, runner, "succeeded")
	done.JobCompletedMessages[0].FinishTime = t0.Add(55 * time.Second)
	ran.JobCompletedMessages = done.JobCompletedMessages
	h.deliver("markmals/ref", withoutRequestIDs(withStats(ran, 0, 0)))

	job, found := h.job("markmals/ref", 1)
	if !found || !job.StartedAt.Equal(t0.Add(10*time.Second)) || !job.FinishedAt.Equal(t0.Add(55*time.Second)) {
		t.Fatalf("job = %+v, %v; want started %v and finished %v, GitHub's times", job, found, t0.Add(10*time.Second), t0.Add(55*time.Second))
	}
	h.slotsSettled()
}

func TestAnOfferWithoutARequestIDIsNotAcquired(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", withoutRequestIDs(available("markmals/ref", 5)))
	h.settle("markmals/ref")

	if count := h.gh.count("AcquireJobs"); count != 0 {
		t.Fatalf("AcquireJobs calls = %d for an offer with no request ID to acquire", count)
	}
}

func TestRedeliveredMessagesAreNoOps(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	assign := assignment("markmals/ref", 1, 1)
	h.deliver("markmals/ref", assign)
	runner := h.waitLive("markmals/ref", 1)[0]

	h.gh.redeliver("markmals/ref", assign)
	start := withStats(started("markmals/ref", 1, runner), 1, 1)
	h.deliver("markmals/ref", start)
	h.gh.redeliver("markmals/ref", start)
	finish := withStats(completed("markmals/ref", 1, runner, "succeeded"), 0, 0)
	h.deliver("markmals/ref", finish)
	finish.JobCompletedMessages[0].Result = "failed"
	h.gh.redeliver("markmals/ref", finish)
	h.settle("markmals/ref")

	if len(h.engine.startedNames()) != 1 || len(h.jobs()) != 1 {
		t.Fatalf("runners started %v, jobs %+v", h.engine.startedNames(), h.jobs())
	}
	if job, _ := h.job("markmals/ref", 1); job.Result != "succeeded" {
		t.Fatalf("job = %+v", job)
	}
	h.slotsSettled()
}

func TestNoRunnerStartsWhileTheLiveRunnersCoverTheAssignedJobs(t *testing.T) {
	h := newTestHarness(t, func(c *config.Config) { c.Pool.Slots = 3 })
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 2, 1, 2))
	h.waitLive("markmals/ref", 2)

	h.deliver("markmals/ref", statistics(2, 0))
	h.deliver("markmals/ref", statistics(1, 0))
	h.settle("markmals/ref")

	if started := h.engine.startedNames(); len(started) != 2 {
		t.Fatalf("runners started = %v for two assigned jobs", started)
	}
	h.waitPolling("markmals/ref", 1)
}

func TestRunnerExitReleasesItsSlot(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 2, 1, 2))
	runners := h.waitLive("markmals/ref", 2)
	h.waitPolling("markmals/ref", 0)
	h.deliver("markmals/ref", statistics(1, 0))

	h.engine.crash(runners[0])

	h.waitPolling("markmals/ref", 1)
	h.slotsSettled()
}

func TestARunnerThatExitsWhileItsJobIsStillAssignedIsReplaced(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]

	h.engine.crash(runner)

	h.eventually("a new runner replaces the one that exited", func() bool {
		live := h.liveFor("markmals/ref")
		return len(live) == 1 && live[0] != runner
	})
	h.slotsSettled()
}

func TestARunnerPastTheJobTimeLimitIsRemoved(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]
	h.deliver("markmals/ref", withStats(started("markmals/ref", 1, runner), 1, 1))

	h.clock.Advance(6*time.Hour - time.Second)
	h.svc.sweepRunners(context.Background())
	if slices.Contains(h.engine.removals(), runner) {
		t.Fatal("a runner inside the time limit was removed")
	}

	h.clock.Advance(time.Second)
	h.svc.sweepRunners(context.Background())
	if !slices.Contains(h.engine.removals(), runner) {
		t.Fatal("a runner at the time limit was not removed")
	}
	h.slotsSettled()
}

func TestIdleRunnersBeyondTheWaitingJobsAreRemoved(t *testing.T) {
	h := newTestHarness(t, func(c *config.Config) { c.Pool.Slots = 3 })
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 3, 1, 2, 3))
	runners := h.waitLive("markmals/ref", 3)
	h.deliver("markmals/ref", withStats(started("markmals/ref", 1, runners[0]), 3, 1))

	h.clock.Advance(idleRunnerTimeout - time.Second)
	h.report("markmals/ref", 1, 1)
	h.svc.sweepRunners(context.Background())
	if removals := h.engine.removals(); len(removals) != 0 {
		t.Fatalf("removals = %v of runners inside the idle limit", removals)
	}

	h.clock.Advance(time.Second)
	h.report("markmals/ref", 2, 1)
	h.svc.sweepRunners(context.Background())
	removals := h.engine.removals()
	if len(removals) != 1 || removals[0] == runners[0] {
		t.Fatalf("removals = %v, want one of the two idle runners with one job waiting", removals)
	}

	h.report("markmals/ref", 1, 1)
	h.svc.sweepRunners(context.Background())
	if live := h.waitLive("markmals/ref", 1); live[0] != runners[0] {
		t.Fatalf("live runners = %v, want only the busy %s", live, runners[0])
	}
	h.slotsSettled()
}

// Messages' statistics can stay stale: GitHub may send none after the last
// job completes. The sweep reads the scale set's own.
func TestAnIdleRunnerIsRemovedWhenFreshStatisticsShowNoJobWaiting(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]
	h.gh.setStats("markmals/ref", 0, 0)
	asked := len(h.gh.callsOfRepository("Get", "markmals/ref"))

	h.clock.Advance(idleRunnerTimeout - time.Second)
	h.svc.sweepRunners(context.Background())
	if len(h.gh.callsOfRepository("Get", "markmals/ref")) != asked || len(h.engine.removals()) != 0 {
		t.Fatalf("with no runner past the idle limit the sweep asked GitHub or removed %v", h.engine.removals())
	}

	h.clock.Advance(time.Second)
	h.svc.sweepRunners(context.Background())

	if removals := h.engine.removals(); len(removals) != 1 || removals[0] != runner {
		t.Fatalf("removals = %v, want the idle %s", removals, runner)
	}
	h.slotsSettled()
	h.settle("markmals/ref")
	if started := h.engine.startedNames(); len(started) != 1 {
		t.Fatalf("runners started = %v; the stale statistics started a replacement", started)
	}
}

func TestAWorkflowWithoutAKnownNameIsRecordedByItsPath(t *testing.T) {
	h := newTestHarness(t)
	delete(h.gh.names, "markmals/ref:.github/workflows/ci.yml")
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))

	if job, _ := h.job("markmals/ref", 1); job.Workflow != ".github/workflows/ci.yml" {
		t.Fatalf("workflow = %q", job.Workflow)
	}
}

func TestARunnerThatFailsToStartReleasesItsSlotAndIsRetriedAfterADelay(t *testing.T) {
	h := newTestHarness(t)
	h.engine.startErr = errStartRefused
	h.start()
	h.enable("markmals/ref", orion)

	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	h.settle("markmals/ref")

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
	h.engine.mu.Lock()
	h.engine.startErr = nil
	h.engine.mu.Unlock()
	h.settle("markmals/ref")
	if jit := h.gh.count("JITConfig"); jit != 1 {
		t.Fatalf("JITConfig calls = %d, want no retry before %v", jit, startRetryDelay)
	}

	h.clock.Advance(startRetryDelay)
	h.settle("markmals/ref")

	h.waitLive("markmals/ref", 1)
}

var errStartRefused = &startError{}

type startError struct{}

func (*startError) Error() string { return "docker refused to start the container" }
