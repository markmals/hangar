// Package docker is the engine that runs each runner as a single-use Docker
// container on an isolated bridge network.
package docker

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/failure"
	"github.com/moby/moby/client"
)

// bridgeName is the Linux interface of the runner network, which the nftables
// rules in deploy/nftables/hangar.nft match.
const bridgeName = "hangar0"

// Config is what the engine needs from the service's configuration.
type Config struct {
	// Pool is the pool's label; the engine labels its runners with it.
	Pool string
	// Network is the Docker network runners join. Open creates it.
	Network string
	// ImageRepository is the repository runner images are tagged in.
	ImageRepository string
	// Dockerfile builds the runner image.
	Dockerfile []byte
	// Limits are the pool's job limits, which the firewall probe runs with.
	Limits engine.Limits
	// Host is the Docker daemon's address; empty means DOCKER_HOST or the
	// default socket.
	Host string
}

// Docker runs runners as Docker containers.
type Docker struct {
	client *client.Client
	cfg    Config
	bridge string
	exits  chan engine.Exit

	// watching ends every ContainerWait when Close cancels it.
	watching     context.Context
	stopWatching context.CancelFunc
	mu           sync.Mutex
	closed       bool
	watchers     sync.WaitGroup
	closeOnce    sync.Once
	closeErr     error
}

var (
	_ engine.Engine      = (*Docker)(nil)
	_ engine.Images      = (*Docker)(nil)
	_ engine.HostChecker = (*Docker)(nil)
)

// Open connects to the Docker daemon and makes sure the runner network exists
// with the settings the firewall relies on.
func Open(ctx context.Context, cfg Config) (*Docker, error) {
	return open(ctx, cfg, bridgeName)
}

func open(ctx context.Context, cfg Config, bridge string) (*Docker, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	opts := []client.Opt{client.WithHostFromEnv()}
	if cfg.Host != "" {
		opts = append(opts, client.WithHost(cfg.Host))
	}
	cli, err := client.New(opts...)
	if err != nil {
		return nil, failure.New(failure.InvalidArgument, "Docker host %q: %v", cfg.Host, err).With("host", cfg.Host)
	}
	d := &Docker{client: cli, cfg: cfg, bridge: bridge, exits: make(chan engine.Exit, 64)}
	d.watching, d.stopWatching = context.WithCancel(context.Background())
	if _, err := cli.Ping(ctx, client.PingOptions{NegotiateAPIVersion: true}); err != nil {
		cli.Close()
		return nil, d.failure(err, "reaching Docker at %s", cli.DaemonHost())
	}
	if err := d.ensureNetwork(ctx); err != nil {
		cli.Close()
		return nil, err
	}
	return d, nil
}

func (c Config) validate() error {
	for _, field := range []struct{ name, value string }{
		{"pool", c.Pool},
		{"network", c.Network},
		{"imageRepository", c.ImageRepository},
	} {
		if field.value == "" {
			return failure.New(failure.InvalidArgument, "the docker engine needs a %s", field.name).With("field", field.name)
		}
	}
	if len(c.Dockerfile) == 0 {
		return failure.New(failure.InvalidArgument, "the docker engine needs the runner Dockerfile").With("field", "dockerfile")
	}
	return nil
}

// Name is the engine's name in the pool configuration.
func (d *Docker) Name() string { return "docker" }

// Exits delivers one event per runner this engine started. It is never
// closed; after Close it delivers nothing more.
func (d *Docker) Exits() <-chan engine.Exit { return d.exits }

// Close stops observing runners and releases the connection to Docker. The
// runners keep running.
func (d *Docker) Close() error {
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed = true
		d.stopWatching()
		d.mu.Unlock()
		d.watchers.Wait()
		d.closeErr = d.client.Close()
	})
	return d.closeErr
}

// failure classifies a Docker error for the service's callers. Docker's
// messages name objects, never their environment, so they are safe to pass on.
func (d *Docker) failure(err error, format string, args ...any) error {
	action := fmt.Sprintf(format, args...)
	code := failure.Unavailable
	switch {
	case cerrdefs.IsNotFound(err):
		code = failure.NotFound
	case cerrdefs.IsConflict(err):
		code = failure.Conflict
	case cerrdefs.IsInvalidArgument(err):
		code = failure.InvalidArgument
	case errors.Is(err, context.DeadlineExceeded):
		code = failure.Timeout
	}
	failed := failure.New(code, "%s: %v", action, err)
	if client.IsErrConnectionFailed(err) {
		failed.With("host", d.client.DaemonHost()).Suggest(
			"systemctl status docker",
			"make sure the service's user can use the Docker socket (on Linux, the docker group)",
		)
	}
	return failed
}
