package docker

import (
	"bytes"
	"net"
	"slices"
	"testing"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

// TestRunnersResolveNamesThroughDockersResolver starts a runner whose script
// requires Docker's embedded resolver in its resolv.conf and a public name it
// resolves there, with the public servers as the resolver's upstreams.
func TestRunnersResolveNamesThroughDockersResolver(t *testing.T) {
	if _, err := net.LookupHost("api.github.com"); err != nil {
		t.Skipf("this machine cannot resolve api.github.com (%v), so no runner can", err)
	}
	f := newFixture(t)
	image := f.runnerImage(t)
	script := "grep -qx 'nameserver 127.0.0.11' /etc/resolv.conf && nslookup api.github.com"
	runner, err := f.docker.Start(t.Context(), f.spec(f.pool+"-dns", image, script))
	if err != nil {
		t.Fatal(err)
	}
	inspect, err := f.client.ContainerInspect(t.Context(), runner.ID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if dns := inspect.Container.HostConfig.DNS; !slices.Equal(dns, upstreamDNS) {
		t.Errorf("DNS = %v, want %v", dns, upstreamDNS)
	}
	if exit := nextExit(t, f.docker); exit.ExitCode != 0 {
		t.Fatalf("exit = %+v, want api.github.com resolved through 127.0.0.11; output:\n%s", exit, containerOutput(t, f.client, runner.ID))
	}
}

func containerOutput(t *testing.T, cli *client.Client, id string) string {
	t.Helper()
	logs, err := cli.ContainerLogs(t.Context(), id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return err.Error()
	}
	defer logs.Close()
	var out bytes.Buffer
	stdcopy.StdCopy(&out, &out, logs)
	return out.String()
}
