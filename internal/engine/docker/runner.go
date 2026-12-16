package docker

import (
	"context"
	"maps"
	"net/netip"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/failure"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// runnerContainer describes the container for one runner. The JIT
// configuration is the only credential and travels only in its environment.
func runnerContainer(spec engine.Spec, pool string) (client.ContainerCreateOptions, error) {
	if err := validateSpec(spec); err != nil {
		return client.ContainerCreateOptions{}, err
	}
	labels := maps.Clone(spec.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	labels[engine.LabelPool] = pool
	return client.ContainerCreateOptions{
		Name: spec.Name,
		Config: &container.Config{
			Image:  spec.Image,
			User:   "runner",
			Cmd:    []string{"/home/runner/run.sh"},
			Env:    []string{"ACTIONS_RUNNER_INPUT_JITCONFIG=" + spec.JITConfig},
			Labels: labels,
		},
		HostConfig: isolatedHostConfig(spec.Network, spec.Limits),
	}, nil
}

func validateSpec(spec engine.Spec) error {
	for _, field := range []struct{ name, value string }{
		{"name", spec.Name},
		{"image", spec.Image},
		{"jitConfig", spec.JITConfig},
		{"network", spec.Network},
	} {
		if field.value == "" {
			return failure.New(failure.InvalidArgument, "a runner needs a %s", field.name).With("field", field.name)
		}
	}
	return nil
}

// upstreamDNS are the DNS servers of every container the engine starts. On a
// user-defined network Docker's embedded resolver forwards each container's
// queries to its configured servers, so jobs still resolve names through
// Docker's resolver while the firewall lets no runner reach a private address,
// not even a LAN resolver.
var upstreamDNS = []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("9.9.9.9")}

// isolatedHostConfig is the host configuration of every container the engine
// starts: the limits, the network, and nothing else of the host. Swap equal to
// memory means the container cannot swap; no restart policy, so a stopped
// runner stays stopped until the service removes it.
func isolatedHostConfig(network string, limits engine.Limits) *container.HostConfig {
	return &container.HostConfig{
		NetworkMode:   container.NetworkMode(network),
		DNS:           upstreamDNS,
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled},
		Resources: container.Resources{
			Memory:     limits.MemoryBytes,
			MemorySwap: limits.MemoryBytes,
			NanoCPUs:   int64(limits.CPUs * 1e9),
			PidsLimit:  new(limits.Processes),
		},
	}
}

// Start creates and starts the runner's container and watches for its exit.
func (d *Docker) Start(ctx context.Context, spec engine.Spec) (engine.Runner, error) {
	opts, err := runnerContainer(spec, d.cfg.Pool)
	if err != nil {
		return engine.Runner{}, err
	}
	if d.watching.Err() != nil {
		return engine.Runner{}, errClosed()
	}
	created, err := d.client.ContainerCreate(ctx, opts)
	if err != nil {
		return engine.Runner{}, d.failure(err, "creating runner %s from %s", spec.Name, spec.Image)
	}
	// Waiting for the next exit before starting means even a runner that
	// exits at once reports its exit.
	watchCtx, stopWatch := context.WithCancel(d.watching)
	wait := d.client.ContainerWait(watchCtx, created.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := d.client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		stopWatch()
		d.discard(ctx, created.ID)
		return engine.Runner{}, d.failure(err, "starting runner %s", spec.Name)
	}
	if !d.addWatcher() {
		stopWatch()
		d.discard(ctx, created.ID)
		return engine.Runner{}, errClosed()
	}
	go d.watch(watchCtx, stopWatch, spec.Name, created.ID, wait)
	return engine.Runner{Name: spec.Name, ID: created.ID, Labels: opts.Config.Labels, StartedAt: time.Now()}, nil
}

func errClosed() error {
	return failure.New(failure.Unavailable, "the docker engine is closed")
}

func (d *Docker) addWatcher() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return false
	}
	d.watchers.Add(1)
	return true
}

// watch reports the runner's exit once, unless Close stops watching first.
func (d *Docker) watch(ctx context.Context, stop context.CancelFunc, name, id string, wait client.ContainerWaitResult) {
	defer d.watchers.Done()
	defer stop()
	exit := engine.Exit{Name: name, ID: id}
	select {
	case result := <-wait.Result:
		exit.ExitCode = int(result.StatusCode)
		if result.Error != nil {
			exit.Error = result.Error.Message
		}
	case err := <-wait.Error:
		if ctx.Err() != nil {
			return
		}
		exit.ExitCode = -1
		exit.Error = "lost track of the runner: " + err.Error()
	case <-ctx.Done():
		return
	}
	select {
	case d.exits <- exit:
	case <-ctx.Done():
	}
}

// discard removes a container that never became a runner.
func (d *Docker) discard(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	d.client.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
}

// Remove kills and deletes the runner's container; its watcher reports the
// exit.
func (d *Docker) Remove(ctx context.Context, name string) error {
	_, err := d.client.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	// A conflict means a removal of the same container is already under way.
	if err == nil || cerrdefs.IsNotFound(err) || cerrdefs.IsConflict(err) {
		return nil
	}
	return d.failure(err, "removing runner %s", name)
}

// List returns the pool's containers, running or exited.
func (d *Docker) List(ctx context.Context) ([]engine.Runner, error) {
	listed, err := d.client.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", engine.LabelPool+"="+d.cfg.Pool),
	})
	if err != nil {
		return nil, d.failure(err, "listing the runners of pool %s", d.cfg.Pool)
	}
	runners := make([]engine.Runner, 0, len(listed.Items))
	for _, c := range listed.Items {
		runners = append(runners, engine.Runner{
			Name:      containerName(c.Names),
			ID:        c.ID,
			Labels:    c.Labels,
			StartedAt: time.Unix(c.Created, 0),
		})
	}
	return runners, nil
}

func containerName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return strings.TrimPrefix(names[0], "/")
}
