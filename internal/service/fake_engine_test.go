package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/markmals/hangar/internal/engine"
)

type fakeRunner struct {
	spec engine.Spec
	id   string
	live bool
}

// fakeEngine runs no containers: a runner is live from Start until Remove or
// crash, each of which reports its one Exit.
type fakeEngine struct {
	mu         sync.Mutex
	slots      int
	runners    map[string]*fakeRunner
	order      []string
	removed    []string
	leftovers  []engine.Runner
	exits      chan engine.Exit
	startErr   error
	violations []string
	nextID     int
	log        *eventLog
	// onStart sees each started runner's spec and how many runners of its
	// repository are live with it.
	onStart func(spec engine.Spec, liveForRepository int)
}

func newFakeEngine(slots int, log *eventLog) *fakeEngine {
	return &fakeEngine{slots: slots, runners: map[string]*fakeRunner{}, exits: make(chan engine.Exit, 1000), log: log}
}

func (e *fakeEngine) Name() string { return "docker" }

func (e *fakeEngine) Start(ctx context.Context, spec engine.Spec) (engine.Runner, error) {
	started, live, err := e.start(ctx, spec)
	if err == nil && e.onStart != nil {
		e.onStart(spec, live)
	}
	return started, err
}

func (e *fakeEngine) start(ctx context.Context, spec engine.Spec) (engine.Runner, int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.startErr != nil {
		return engine.Runner{}, 0, e.startErr
	}
	if err := ctx.Err(); err != nil {
		return engine.Runner{}, 0, err
	}
	if live := e.liveLocked(); live >= e.slots {
		e.violations = append(e.violations, fmt.Sprintf("started %s with %d runners live and %d slots", spec.Name, live, e.slots))
	}
	e.nextID++
	runner := &fakeRunner{spec: spec, id: fmt.Sprintf("container-%d", e.nextID), live: true}
	e.runners[spec.Name] = runner
	e.order = append(e.order, spec.Name)
	e.log.add("start " + spec.Name)
	repository := spec.Labels[engine.LabelRepository]
	liveForRepository := 0
	for _, each := range e.runners {
		if each.live && each.spec.Labels[engine.LabelRepository] == repository {
			liveForRepository++
		}
	}
	return engine.Runner{Name: spec.Name, ID: runner.id, Labels: spec.Labels, StartedAt: time.Now()}, liveForRepository, nil
}

func (e *fakeEngine) Remove(ctx context.Context, name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.removed = append(e.removed, name)
	e.log.add("remove " + name)
	e.exitLocked(name, 137)
	return nil
}

// crash ends a live runner on its own, as a runner whose job ended does.
func (e *fakeEngine) crash(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.exitLocked(name, 1)
}

func (e *fakeEngine) exitLocked(name string, code int) {
	runner, found := e.runners[name]
	if !found || !runner.live {
		return
	}
	runner.live = false
	e.log.add("exit " + name)
	e.exits <- engine.Exit{Name: name, ID: runner.id, ExitCode: code}
}

func (e *fakeEngine) List(ctx context.Context) ([]engine.Runner, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]engine.Runner(nil), e.leftovers...), nil
}

func (e *fakeEngine) Exits() <-chan engine.Exit { return e.exits }

func (e *fakeEngine) Close() error { return nil }

func (e *fakeEngine) liveLocked() int {
	live := 0
	for _, runner := range e.runners {
		if runner.live {
			live++
		}
	}
	return live
}

func (e *fakeEngine) live() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.liveLocked()
}

// liveNames lists live runners in start order.
func (e *fakeEngine) liveNames() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var names []string
	for _, name := range e.order {
		if e.runners[name].live {
			names = append(names, name)
		}
	}
	return names
}

func (e *fakeEngine) startedNames() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.order...)
}

func (e *fakeEngine) spec(name string) engine.Spec {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runners[name].spec
}

func (e *fakeEngine) containerID(name string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runners[name].id
}

func (e *fakeEngine) removals() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.removed...)
}

func (e *fakeEngine) violationList() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.violations...)
}

// fakeImages builds images instantly unless a gate holds the build, and
// answers Current at once unless currentGate holds it.
type fakeImages struct {
	mu          sync.Mutex
	current     *engine.Image
	builds      []string
	gate        chan struct{}
	currentGate chan struct{}
}

func image(version string) engine.Image {
	return engine.Image{
		Reference:     "hangar-runner:" + version,
		ID:            "sha256:" + version,
		RunnerVersion: version,
		BuiltAt:       time.Date(2026, 12, 16, 17, 55, 0, 0, time.UTC),
	}
}

func (i *fakeImages) Current(ctx context.Context) (*engine.Image, error) {
	i.mu.Lock()
	gate := i.currentGate
	i.mu.Unlock()
	if gate != nil {
		<-gate
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.current, nil
}

func (i *fakeImages) Find(ctx context.Context, runnerVersion string) (*engine.Image, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.current != nil && i.current.RunnerVersion == runnerVersion {
		return i.current, nil
	}
	return nil, nil
}

func (i *fakeImages) Build(ctx context.Context, runnerVersion string) (engine.Image, error) {
	i.mu.Lock()
	gate := i.gate
	i.builds = append(i.builds, runnerVersion)
	i.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return engine.Image{}, errors.New("build canceled")
		}
	}
	built := image(runnerVersion)
	i.mu.Lock()
	defer i.mu.Unlock()
	i.current = &built
	return built, nil
}

func (i *fakeImages) buildCount() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return len(i.builds)
}

type fakeChecker struct{}

func (fakeChecker) CheckHost(ctx context.Context, targets engine.ProbeTargets) []engine.Check {
	return []engine.Check{
		{Name: "engine", Status: engine.Pass, Message: "Docker 28.4.0 answers"},
		{Name: "firewall", Status: engine.Pass, Message: fmt.Sprintf("the probe could not reach port %d", targets.SSHPort)},
	}
}

// manualClock is a clock that moves only when the test advances it.
type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// eventLog orders calls across fakes, for tests about what happens first.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

// index is the position of the first event equal to event, or -1.
func (l *eventLog) index(event string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, e := range l.events {
		if e == event {
			return i
		}
	}
	return -1
}

// lastIndex is the position of the last event equal to event, or -1.
func (l *eventLog) lastIndex(event string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.events) - 1; i >= 0; i-- {
		if l.events[i] == event {
			return i
		}
	}
	return -1
}
