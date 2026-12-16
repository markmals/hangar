package docker

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/engine"
	"github.com/moby/moby/client"
)

// testDockerfile builds a runner image small enough to build in a test: its
// run.sh runs the JIT configuration as a shell command, so a test chooses how
// the runner behaves through the one input the engine passes it.
const testDockerfile = `ARG RUNNER_VERSION
FROM busybox:1.37
RUN adduser -D runner && printf '#!/bin/sh\nexec sh -c "$ACTIONS_RUNNER_INPUT_JITCONFIG"\n' > /home/runner/run.sh && chmod 0755 /home/runner/run.sh
USER runner
`

var daemon = sync.OnceValues(func() (string, error) {
	host := os.Getenv("DOCKER_HOST")
	if host == "" {
		out, err := exec.Command("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
		if err == nil {
			host = strings.TrimSpace(string(out))
		}
	}
	opts := []client.Opt{}
	if host != "" {
		opts = append(opts, client.WithHost(host))
	}
	cli, err := client.New(opts...)
	if err != nil {
		return host, err
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = cli.Ping(ctx, client.PingOptions{})
	return host, err
})

// dockerHost returns the address of a Docker daemon that answers, or skips the
// test when none does.
func dockerHost(t *testing.T) string {
	t.Helper()
	host, err := daemon()
	if err != nil {
		t.Skipf("no Docker daemon answers (%v); on a Mac, `colima start` provides one", err)
	}
	return host
}

func uniqueID() string {
	return fmt.Sprintf("%08x", rand.Uint32())
}

type fixture struct {
	docker  *Docker
	client  *client.Client
	host    string
	pool    string
	network string
	bridge  string
	repo    string
}

// newFixture opens an engine with its own pool, network, bridge and image
// repository, and removes all of them when the test ends.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	id := uniqueID()
	f := &fixture{
		host:    dockerHost(t),
		pool:    "hangar-test-" + id,
		network: "hangar-test-" + id,
		bridge:  "hgt" + id,
		repo:    "hangar-test-" + id,
	}
	cli, err := client.New(client.WithHost(f.hostOrDefault()))
	if err != nil {
		t.Fatal(err)
	}
	f.client = cli
	t.Cleanup(func() { f.removeEverything(t) })
	f.docker = f.open(t, f.pool)
	return f
}

func (f *fixture) hostOrDefault() string {
	if f.host == "" {
		return client.DefaultDockerHost
	}
	return f.host
}

func (f *fixture) config(pool string) Config {
	return Config{
		Pool:            pool,
		Network:         f.network,
		ImageRepository: f.repo,
		Dockerfile:      []byte(testDockerfile),
		Host:            f.host,
	}
}

// open opens another engine for pool on the fixture's network.
func (f *fixture) open(t *testing.T, pool string) *Docker {
	t.Helper()
	d, err := open(t.Context(), f.config(pool), f.bridge)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func (f *fixture) removeEverything(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	containers, err := f.client.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("network", f.network),
	})
	if err != nil {
		t.Errorf("listing test containers: %v", err)
	}
	for _, c := range containers.Items {
		f.client.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true})
	}
	f.client.NetworkRemove(ctx, f.network, client.NetworkRemoveOptions{})
	images, _ := f.client.ImageList(ctx, client.ImageListOptions{Filters: make(client.Filters).Add("reference", f.repo)})
	for _, img := range images.Items {
		f.client.ImageRemove(ctx, img.ID, client.ImageRemoveOptions{Force: true, PruneChildren: true})
	}
	f.client.Close()
}

// runnerImage builds the test runner image and returns its reference.
func (f *fixture) runnerImage(t *testing.T) string {
	t.Helper()
	img, err := f.docker.Build(t.Context(), "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	return img.Reference
}

func (f *fixture) spec(name, image, script string) engine.Spec {
	return engine.Spec{
		Name:      name,
		Image:     image,
		JITConfig: script,
		Limits:    engine.Limits{MemoryBytes: 64 << 20, CPUs: 0.5, Processes: 64},
		Network:   f.network,
		Labels:    map[string]string{engine.LabelRepository: "markmals/hangar-test"},
	}
}

// nextExit returns the next exit d reports, failing the test after a minute.
func nextExit(t *testing.T, d *Docker) engine.Exit {
	t.Helper()
	select {
	case exit := <-d.Exits():
		return exit
	case <-time.After(time.Minute):
		t.Fatal("no exit reported within a minute")
		return engine.Exit{}
	}
}
