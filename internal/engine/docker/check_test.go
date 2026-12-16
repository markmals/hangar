package docker

import (
	"bytes"
	"context"
	"net/netip"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/engine"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const probeTestImage = "python:3.13-alpine"

func TestCheckHostGivesEveryCheckThatDoesNotPassARepair(t *testing.T) {
	f := newFixture(t)
	f.runnerImage(t)
	checks := f.docker.CheckHost(t.Context(), engine.ProbeTargets{SSHPort: 2222})
	var names []string
	for _, check := range checks {
		names = append(names, check.Name)
		if check.Status != engine.Pass && check.Repair == "" {
			t.Errorf("%s %s without a repair: %s", check.Name, check.Status, check.Message)
		}
	}
	if strings.Join(names, " ") != "engine network firewall image" {
		t.Fatalf("checks = %q, want engine network firewall image", names)
	}
	for _, check := range []engine.Check{checks[0], checks[1], checks[3]} {
		if check.Status != engine.Pass {
			t.Errorf("%s = %+v, want pass", check.Name, check)
		}
	}
	if checks[3].Details["runnerVersion"] != "1.0.0" {
		t.Errorf("image details = %v, want the runner version", checks[3].Details)
	}
	firewall := checks[2]
	if firewall.Status == engine.Pass {
		t.Fatalf("firewall = %+v, want no pass: the test image cannot probe and the test host has no hangar rules", firewall)
	}
	if runtime.GOOS != "linux" && !strings.Contains(firewall.Message, "Linux") {
		t.Errorf("firewall = %+v, want a warning that the checks need Linux", firewall)
	}
}

func TestCheckHostWarnsThatTheFirewallNeedsAnImageToProbeWith(t *testing.T) {
	f := newFixture(t)
	checks := f.docker.CheckHost(t.Context(), engine.ProbeTargets{SSHPort: 2222})
	image := checks[3]
	if image.Status != engine.Warn || image.Repair != "hangar image build" {
		t.Fatalf("image = %+v, want a warning repaired by hangar image build", image)
	}
	if runtime.GOOS == "linux" {
		firewall := checks[2]
		if firewall.Status != engine.Warn || firewall.Repair != "hangar image build" {
			t.Fatalf("firewall = %+v, want a warning repaired by hangar image build", firewall)
		}
	}
}

// TestProbeTellsReachedRefusedAndBlockedApart runs the real probe script on a
// network without hangar's rules, against a listener it controls.
func TestProbeTellsReachedRefusedAndBlockedApart(t *testing.T) {
	f := newFixture(t)
	pull(t, f.client, probeTestImage)
	probeNet := f.network + "-open"
	created, err := f.client.NetworkCreate(t.Context(), probeNet, client.NetworkCreateOptions{Driver: "bridge"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.client.NetworkRemove(context.Background(), created.ID, client.NetworkRemoveOptions{}) })
	listener, subnet := startListener(t, f.client, probeNet)
	nobody := lastAddress(subnet)

	plan := probePlan{
		Reach: []probeTarget{{Name: "web", URL: "http://" + listener.String() + ":8000/"}},
		Block: []probeTarget{
			{Name: "open", Address: listener.String(), Port: 8000},
			{Name: "closed", Address: listener.String(), Port: 9},
			{Name: "nobody", Address: nobody.String(), Port: 80},
		},
		Timeout: 2,
	}
	results, err := f.docker.runProbe(t.Context(), probeTestImage, probeNet, plan)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := map[string]probeOutcome{}
	for _, r := range results {
		outcomes[r.Name] = r.Outcome
	}
	if outcomes["web"] != reached || outcomes["open"] != reached || outcomes["closed"] != refused || !outcomes["nobody"].blocked() {
		t.Fatalf("results = %+v, want web and open reached, closed refused, nobody blocked", results)
	}
	probes, err := f.client.ContainerList(t.Context(), client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", labelProbe+"="+f.pool),
	})
	if err != nil || len(probes.Items) != 0 {
		t.Fatalf("probe containers %d err %v, want the probe removed", len(probes.Items), err)
	}
}

func pull(t *testing.T, cli *client.Client, ref string) {
	t.Helper()
	resp, err := cli.ImagePull(t.Context(), ref, client.ImagePullOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// startListener starts an HTTP server on port 8000 of network and returns its
// address and the network's subnet once it serves.
func startListener(t *testing.T, cli *client.Client, network string) (netip.Addr, netip.Prefix) {
	t.Helper()
	created, err := cli.ContainerCreate(t.Context(), client.ContainerCreateOptions{
		Config:     &container.Config{Image: probeTestImage, Cmd: []string{"python3", "-u", "-m", "http.server", "8000"}},
		HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode(network)},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cli.ContainerRemove(context.Background(), created.ID, client.ContainerRemoveOptions{Force: true})
	})
	if _, err := cli.ContainerStart(t.Context(), created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	waitForLog(t, cli, created.ID, "Serving HTTP")
	inspect, err := cli.ContainerInspect(t.Context(), created.ID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := inspect.Container.NetworkSettings.Networks[network]
	netInspect, err := cli.NetworkInspect(t.Context(), network, client.NetworkInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return endpoint.IPAddress, netInspect.Network.IPAM.Config[0].Subnet
}

func waitForLog(t *testing.T, cli *client.Client, id, text string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		logs, err := cli.ContainerLogs(t.Context(), id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		stdcopy.StdCopy(&out, &out, logs)
		logs.Close()
		if strings.Contains(out.String(), text) {
			return
		}
	}
	t.Fatalf("container %s never logged %q", id, text)
}

// lastAddress is the subnet's highest host address, which Docker assigns
// last, so nothing answers there.
func lastAddress(subnet netip.Prefix) netip.Addr {
	b := subnet.Masked().Addr().As4()
	host := uint32(1)<<(32-subnet.Bits()) - 2
	v := (uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])) + host
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}
