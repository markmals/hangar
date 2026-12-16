package docker

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/markmals/hangar/internal/engine"
	"github.com/markmals/hangar/internal/failure"
	"github.com/moby/moby/api/types/container"
	"pgregory.net/rapid"
)

func exampleSpec() engine.Spec {
	return engine.Spec{
		Name:      "tangerine-0a1b2c3d",
		Image:     "hangar-runner:2.330.0",
		JITConfig: "eyJqaXQiOiJjb25maWcifQ==",
		Limits:    engine.Limits{MemoryBytes: 6 << 30, CPUs: 10, Processes: 4096},
		Network:   "hangar-runners",
		Labels:    map[string]string{engine.LabelRepository: "markmals/trove", "dev.hangar.request": "42"},
	}
}

func TestRunnerContainerRunsTheRunnerAsRunnerWithItsJITConfig(t *testing.T) {
	opts, err := runnerContainer(exampleSpec(), "tangerine")
	if err != nil {
		t.Fatal(err)
	}
	if opts.Name != "tangerine-0a1b2c3d" {
		t.Errorf("name = %q, want the spec's name", opts.Name)
	}
	cfg := opts.Config
	if cfg.Image != "hangar-runner:2.330.0" || cfg.User != "runner" {
		t.Errorf("image %q user %q, want the spec's image as runner", cfg.Image, cfg.User)
	}
	if len(cfg.Cmd) != 1 || cfg.Cmd[0] != "/home/runner/run.sh" {
		t.Errorf("cmd = %q, want /home/runner/run.sh", cfg.Cmd)
	}
	want := "ACTIONS_RUNNER_INPUT_JITCONFIG=eyJqaXQiOiJjb25maWcifQ=="
	if len(cfg.Env) != 1 || cfg.Env[0] != want {
		t.Errorf("env = %q, want only the JIT configuration", cfg.Env)
	}
	if opts.HostConfig.NetworkMode != "hangar-runners" {
		t.Errorf("network = %q, want the spec's network", opts.HostConfig.NetworkMode)
	}
}

func TestRunnerContainerIsBoundByTheSpecLimitsWithoutSwap(t *testing.T) {
	opts, err := runnerContainer(exampleSpec(), "tangerine")
	if err != nil {
		t.Fatal(err)
	}
	res := opts.HostConfig.Resources
	if res.Memory != 6<<30 || res.MemorySwap != 6<<30 {
		t.Errorf("memory %d swap %d, want both 6 GiB so the runner cannot swap", res.Memory, res.MemorySwap)
	}
	if res.NanoCPUs != 10_000_000_000 {
		t.Errorf("NanoCPUs = %d, want 10 CPUs", res.NanoCPUs)
	}
	if res.PidsLimit == nil || *res.PidsLimit != 4096 {
		t.Errorf("PidsLimit = %v, want 4096", res.PidsLimit)
	}
}

func TestRunnerContainerResolvesNamesThroughPublicDNSServers(t *testing.T) {
	opts, err := runnerContainer(exampleSpec(), "tangerine")
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("9.9.9.9")}
	if !slices.Equal(opts.HostConfig.DNS, want) {
		t.Errorf("DNS = %v, want %v", opts.HostConfig.DNS, want)
	}
}

func TestRunnerContainerCarriesThePoolLabelOverAnyLabelOfTheSpec(t *testing.T) {
	spec := exampleSpec()
	spec.Labels[engine.LabelPool] = "another-pool"
	opts, err := runnerContainer(spec, "tangerine")
	if err != nil {
		t.Fatal(err)
	}
	labels := opts.Config.Labels
	if labels[engine.LabelPool] != "tangerine" {
		t.Errorf("pool label = %q, want the engine's pool", labels[engine.LabelPool])
	}
	if labels[engine.LabelRepository] != "markmals/trove" || labels["dev.hangar.request"] != "42" {
		t.Errorf("labels = %v, want the spec's labels kept", labels)
	}
	if spec.Labels[engine.LabelPool] != "another-pool" {
		t.Error("building the container changed the caller's labels")
	}
}

func TestRunnerContainerNeverGetsHostAccess(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		spec := engine.Spec{
			Name:      rapid.StringMatching(`[a-z]{1,8}-[0-9a-f]{8}`).Draw(t, "name"),
			Image:     rapid.StringMatching(`[a-z-]{1,12}:[0-9.]{1,8}`).Draw(t, "image"),
			JITConfig: rapid.StringMatching(`[A-Za-z0-9+/=]{1,64}`).Draw(t, "jit"),
			Limits: engine.Limits{
				MemoryBytes: rapid.Int64Range(0, 64<<30).Draw(t, "memory"),
				CPUs:        rapid.Float64Range(0, 64).Draw(t, "cpus"),
				Processes:   rapid.Int64Range(0, 1<<16).Draw(t, "processes"),
			},
			Network: rapid.StringMatching(`[a-z-]{1,16}`).Draw(t, "network"),
			Labels:  rapid.MapOf(rapid.StringMatching(`[a-z.]{1,12}`), rapid.String()).Draw(t, "labels"),
		}
		opts, err := runnerContainer(spec, "tangerine")
		if err != nil {
			t.Fatal(err)
		}
		host := opts.HostConfig
		if len(host.Binds) > 0 || len(host.Mounts) > 0 || len(host.VolumesFrom) > 0 || len(opts.Config.Volumes) > 0 {
			t.Fatalf("runner gets host paths or volumes: %+v", host)
		}
		if host.Privileged || host.PublishAllPorts || len(host.PortBindings) > 0 || len(opts.Config.ExposedPorts) > 0 {
			t.Fatalf("runner is privileged or publishes ports: %+v", host)
		}
		if len(host.CapAdd) > 0 || len(host.Devices) > 0 || host.PidMode != "" || host.IpcMode != "" || host.UsernsMode != "" {
			t.Fatalf("runner shares host namespaces, devices or capabilities: %+v", host)
		}
		if host.RestartPolicy.Name != container.RestartPolicyDisabled || host.AutoRemove {
			t.Fatalf("restart policy %q autoremove %v, want no restarts and an exit status to read", host.RestartPolicy.Name, host.AutoRemove)
		}
		if string(host.NetworkMode) != spec.Network {
			t.Fatalf("network = %q, want %q", host.NetworkMode, spec.Network)
		}
		if len(host.DNS) == 0 || slices.ContainsFunc(host.DNS, firewalled) {
			t.Fatalf("DNS = %v, want only servers the firewall lets runners reach", host.DNS)
		}
	})
}

// firewalled reports whether deploy/nftables/hangar.nft keeps runners from addr.
func firewalled(addr netip.Addr) bool {
	shared := netip.MustParsePrefix("100.64.0.0/10")
	return addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLoopback() || shared.Contains(addr)
}

func TestRunnerContainerRefusesAnIncompleteSpec(t *testing.T) {
	for _, tc := range []struct {
		field  string
		blanks func(*engine.Spec)
	}{
		{"name", func(s *engine.Spec) { s.Name = "" }},
		{"image", func(s *engine.Spec) { s.Image = "" }},
		{"jitConfig", func(s *engine.Spec) { s.JITConfig = "" }},
		{"network", func(s *engine.Spec) { s.Network = "" }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			spec := exampleSpec()
			tc.blanks(&spec)
			_, err := runnerContainer(spec, "tangerine")
			if !failure.Is(err, failure.InvalidArgument) {
				t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
			}
			if got := failure.As(err).Details["field"]; got != tc.field {
				t.Errorf("details.field = %v, want %q", got, tc.field)
			}
		})
	}
}
