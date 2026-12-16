// Package engine defines what a runner engine does for the service. The
// service decides when a runner starts and stops; an engine decides how it
// runs. Every operation is a request with a plain-data result and a runner's
// exit is an event, so the same contract can later cross a process boundary to
// an engine written in another language: nothing here may need shared memory
// or a callback into the service.
package engine

import (
	"context"
	"time"
)

// Label keys every engine attaches to the runners it starts.
const (
	LabelPool       = "dev.hangar.pool"
	LabelRepository = "dev.hangar.repository"
)

// Limits bound one runner.
type Limits struct {
	MemoryBytes int64
	CPUs        float64
	Processes   int64
}

// Spec is everything needed to start one single-job runner.
type Spec struct {
	// Name is unique among the engine's runners and is the runner's name at
	// GitHub.
	Name string
	// Image is the runner image reference.
	Image string
	// JITConfig is the encoded just-in-time runner configuration. It is a
	// credential: never log it, persist it or return it.
	JITConfig string
	Limits    Limits
	// Network names the network policy the runner is attached to.
	Network string
	// Labels are stored with the runner and returned by List. Start adds the
	// pool label itself.
	Labels map[string]string
}

// Runner is a runner the engine started.
type Runner struct {
	Name      string
	ID        string
	Labels    map[string]string
	StartedAt time.Time
}

// Exit reports that a runner stopped. Every started runner produces exactly
// one Exit, including a runner that Remove stopped.
type Exit struct {
	Name     string
	ID       string
	ExitCode int
	// Error is set when the engine could not observe the runner's end and
	// reports it as exited.
	Error string
}

// Engine starts, observes and removes single-job runners for one pool.
type Engine interface {
	// Name is the engine's name in the pool configuration, such as "docker".
	Name() string
	// Start starts a runner from spec and returns once it is running.
	Start(ctx context.Context, spec Spec) (Runner, error)
	// Remove stops and deletes a runner. Removing a runner that does not
	// exist is not an error.
	Remove(ctx context.Context, name string) error
	// List returns the runners this engine started for its pool, running or
	// exited and not yet removed, so the service can clean up after a restart.
	List(ctx context.Context) ([]Runner, error)
	// Exits delivers one event per runner exit.
	Exits() <-chan Exit
	// Close stops observing runners. It does not remove them.
	Close() error
}

// Image is a runner image an engine can start runners from.
type Image struct {
	Reference     string
	ID            string
	RunnerVersion string
	BuiltAt       time.Time
}

// Images builds and finds runner images.
type Images interface {
	// Current returns the newest image built for the pool, or nil when none
	// exists.
	Current(ctx context.Context) (*Image, error)
	// Find returns the image built for runnerVersion, or nil when none exists.
	Find(ctx context.Context, runnerVersion string) (*Image, error)
	// Build builds the image for runnerVersion and returns it.
	Build(ctx context.Context, runnerVersion string) (Image, error)
}

// CheckStatus is the outcome of one host check.
type CheckStatus string

const (
	Pass CheckStatus = "pass"
	Warn CheckStatus = "warn"
	Fail CheckStatus = "fail"
)

// Check is one read-only check of the host, with its repair when it does not
// pass.
type Check struct {
	// Name is one of engine, network, firewall, image (engine checks) or
	// credential, service (service checks).
	Name    string
	Status  CheckStatus
	Message string
	Repair  string
	Details map[string]any
}

// ProbeTargets are the service's own addresses the firewall probe must fail
// to reach, beyond those the engine discovers on the host.
type ProbeTargets struct {
	// SSHPort is the service's SSH port on this host.
	SSHPort int
}

// HostChecker checks the parts of the host an engine depends on: its own
// access, the runner network, the firewall (with a probe runner) and the
// runner image.
type HostChecker interface {
	CheckHost(ctx context.Context, targets ProbeTargets) []Check
}
