package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/actions/scaleset"
	"pgregory.net/rapid"

	"github.com/markmals/hangar/internal/config"
	"github.com/markmals/hangar/internal/engine"
)

// TestSlotInvariantsHoldForAnyInterleaving drives three scale sets with random
// sequences of jobs GitHub assigns or offers, jobs that start, complete or are
// canceled, runner exits and idle sweeps. After every step it checks that no
// more runners live than there are slots, that no poll reported more capacity
// than was free, that every held slot belongs to a live runner, and that once
// the service settles every repository has a runner per assigned job or no
// slot is free. Every runner start is checked too: a repository's live
// runners, the new one among them, never outnumber the jobs GitHub last said
// were assigned to its scale set.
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
		github := newGitHubModel(h)
		var mu sync.Mutex
		var broken []string
		report := func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			broken = append(broken, fmt.Sprintf(format, args...))
		}
		h.gh.onPoll = func(ctx context.Context, repository string, capacity int) {
			if live := h.engine.live(); ctx.Err() == nil && capacity > slots-live {
				report("%s polled with %d free of %d, %d live", repository, capacity, slots, live)
			}
		}
		h.engine.onStart = func(spec engine.Spec, liveForRepository int) {
			repository := spec.Labels[engine.LabelRepository]
			assigned := 0
			if stats := h.svc.sessions.stats(repository); stats != nil {
				assigned = stats.TotalAssignedJobs
			}
			if liveForRepository > assigned {
				report("started %s with %d runners of %s live and %d jobs assigned", spec.Name, liveForRepository, repository, assigned)
			}
		}
		h.gh.acquire = github.acquire
		h.start()
		for _, repository := range repositories {
			h.enable(repository, orion)
		}
		acked := func(id int) { h.eventually("ack", func() bool { return h.gh.isAcked(id) }) }

		rt.Repeat(map[string]func(*rapid.T){
			"assigned": func(rt *rapid.T) {
				repository := rapid.SampledFrom(repositories).Draw(rt, "repository")
				acked(github.assign(repository, rapid.IntRange(1, 3).Draw(rt, "jobs")))
			},
			"offered": func(rt *rapid.T) {
				repository := rapid.SampledFrom(repositories).Draw(rt, "repository")
				acked(github.offer(repository, rapid.IntRange(1, 3).Draw(rt, "jobs")))
			},
			"started": func(rt *rapid.T) {
				var idle []string
				for _, runner := range h.engine.liveNames() {
					repository := h.engine.spec(runner).Labels[engine.LabelRepository]
					if !github.isRunning(runner) && len(github.waiting(repository)) > 0 {
						idle = append(idle, runner)
					}
				}
				if len(idle) == 0 {
					rt.Skip("no idle runner has a job to take")
				}
				runner := rapid.SampledFrom(idle).Draw(rt, "runner")
				repository := h.engine.spec(runner).Labels[engine.LabelRepository]
				acked(github.start(repository, github.waiting(repository)[0], runner))
			},
			"completed": func(rt *rapid.T) {
				running := github.runningJobs()
				if len(running) == 0 {
					rt.Skip("no job runs")
				}
				job := rapid.SampledFrom(running).Draw(rt, "job")
				acked(github.complete(job.repository, job.requestID, "succeeded"))
				h.slotsSettled()
			},
			"canceled": func(rt *rapid.T) {
				var waiting []modelJob
				for _, repository := range repositories {
					for _, requestID := range github.waiting(repository) {
						waiting = append(waiting, modelJob{repository, requestID})
					}
				}
				if len(waiting) == 0 {
					rt.Skip("no job waits")
				}
				job := rapid.SampledFrom(waiting).Draw(rt, "job")
				acked(github.complete(job.repository, job.requestID, "canceled"))
			},
			"runner exits": func(rt *rapid.T) {
				live := h.engine.liveNames()
				if len(live) == 0 {
					rt.Skip("no live runner")
				}
				runner := rapid.SampledFrom(live).Draw(rt, "runner")
				h.engine.crash(runner)
				if job, found := github.jobOf(runner); found {
					acked(github.complete(job.repository, job.requestID, "failed"))
				}
				h.slotsSettled()
			},
			"idle sweep": func(rt *rapid.T) {
				h.clock.Advance(idleRunnerTimeout)
				h.svc.sweepRunners(context.Background())
				h.slotsSettled()
			},
			"": func(rt *rapid.T) {
				h.eventually("every repository has a runner per assigned job, or no slot is free", func() bool {
					used, total := h.svc.slots.usage()
					if used >= total {
						return true
					}
					for _, repository := range repositories {
						if len(h.liveFor(repository)) < github.assignedCount(repository) {
							return false
						}
					}
					return true
				})
				requireNoViolations(rt, h.engine)
				mu.Lock()
				defer mu.Unlock()
				if len(broken) > 0 {
					rt.Fatalf("invariant broken: %v", broken)
				}
				if used, total := h.svc.slots.usage(); used > total || used < h.engine.live() {
					rt.Fatalf("slots used %d of %d with %d live runners", used, total, h.engine.live())
				}
			},
		})
		h.slotsSettled()
	})
}

type modelJob struct {
	repository string
	requestID  int64
}

// githubModel is what GitHub knows of each scale set: the jobs assigned to it
// and the runner running each, which the statistics of every message it sends
// report. GitHub assigns the jobs it grants to AcquireJobs.
type githubModel struct {
	h           *harness
	mu          sync.Mutex
	nextRequest int64
	// assigned maps each repository's assigned jobs to the runner running
	// them, "" while they wait.
	assigned map[string]map[int64]string
}

func newGitHubModel(h *harness) *githubModel {
	return &githubModel{h: h, assigned: map[string]map[int64]string{}}
}

// postLocked sends the message with the scale set's statistics, which the
// scale set reports from then on too. GitHub sends no request IDs with the
// jobs it assigns; only offers carry them.
func (m *githubModel) postLocked(repository string, message *scaleset.RunnerScaleSetMessage) int {
	running := 0
	for _, runner := range m.assigned[repository] {
		if runner != "" {
			running++
		}
	}
	m.h.gh.setStats(repository, len(m.assigned[repository]), running)
	if len(message.JobAvailableMessages) == 0 {
		withoutRequestIDs(message)
	}
	return m.h.gh.post(repository, withStats(message, len(m.assigned[repository]), running))
}

func (m *githubModel) newRequestsLocked(count int) []int64 {
	ids := make([]int64, count)
	for i := range ids {
		m.nextRequest++
		ids[i] = m.nextRequest
	}
	return ids
}

func (m *githubModel) assignLocked(repository string, ids []int64) int {
	if m.assigned[repository] == nil {
		m.assigned[repository] = map[int64]string{}
	}
	for _, id := range ids {
		m.assigned[repository][id] = ""
	}
	return m.postLocked(repository, assignment(repository, 0, ids...))
}

func (m *githubModel) assign(repository string, count int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.assignLocked(repository, m.newRequestsLocked(count))
}

func (m *githubModel) offer(repository string, count int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.postLocked(repository, available(repository, m.newRequestsLocked(count)...))
}

func (m *githubModel) acquire(repository string, ids []int64) []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.assignLocked(repository, ids)
	return ids
}

func (m *githubModel) start(repository string, requestID int64, runner string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.assigned[repository][requestID] = runner
	return m.postLocked(repository, started(repository, requestID, runner))
}

func (m *githubModel) complete(repository string, requestID int64, result string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	runner := m.assigned[repository][requestID]
	delete(m.assigned[repository], requestID)
	return m.postLocked(repository, completed(repository, requestID, runner, result))
}

func (m *githubModel) assignedCount(repository string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.assigned[repository])
}

// waiting lists the repository's assigned jobs no runner runs, in order.
func (m *githubModel) waiting(repository string) []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []int64
	for id, runner := range m.assigned[repository] {
		if runner == "" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (m *githubModel) runningJobs() []modelJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	var jobs []modelJob
	for repository, jobsOf := range m.assigned {
		for id, runner := range jobsOf {
			if runner != "" {
				jobs = append(jobs, modelJob{repository, id})
			}
		}
	}
	slices.SortFunc(jobs, func(a, b modelJob) int { return int(a.requestID - b.requestID) })
	return jobs
}

func (m *githubModel) jobOf(runner string) (modelJob, bool) {
	for _, job := range m.runningJobs() {
		m.mu.Lock()
		running := m.assigned[job.repository][job.requestID]
		m.mu.Unlock()
		if running == runner {
			return job, true
		}
	}
	return modelJob{}, false
}

func (m *githubModel) isRunning(runner string) bool {
	_, found := m.jobOf(runner)
	return found
}
