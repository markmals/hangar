package docker

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/markmals/hangar/internal/engine"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// probeScript needs only python3, which the runner image has.
//
//go:embed probe.py
var probeScript string

// labelProbe marks probe containers, which are not runners, with their pool.
const labelProbe = "dev.hangar.probe"

// probeDeadline bounds a whole probe; the plan's timeouts end it far sooner.
const probeDeadline = time.Minute

// checkFirewall proves the rules with a probe container on the runner network.
func (d *Docker) checkFirewall(ctx context.Context, networkReady bool, img *engine.Image, targets engine.ProbeTargets) engine.Check {
	check := engine.Check{Name: "firewall", Details: map[string]any{}}
	switch {
	case runtime.GOOS != "linux":
		check.Status, check.Message = engine.Warn, "firewall checks need Linux: here Docker runs in a VM whose network is not this host's"
		check.Repair = "run hangar host check on the Linux host that runs the service"
	case !networkReady:
		check.Status, check.Message = engine.Fail, "not probed: the runner network is not ready"
		check.Repair = d.networkRepair()
	case img == nil:
		check.Status, check.Message = engine.Warn, "not probed: there is no runner image to probe with"
		check.Repair = "hangar image build"
	default:
		return d.probeFirewall(ctx, img.Reference, targets)
	}
	return check
}

func (d *Docker) probeFirewall(ctx context.Context, image string, targets engine.ProbeTargets) engine.Check {
	host, err := readHostNetwork()
	if err != nil {
		return engine.Check{
			Name: "firewall", Status: engine.Fail, Details: map[string]any{},
			Message: "reading this host's routes and addresses: " + err.Error(),
			Repair:  "make sure /proc/net/route is readable by the service, then run hangar host check again",
		}
	}
	plan, notProbed := probePlanFor(host, targets.SSHPort)
	results, err := d.runProbe(ctx, image, d.cfg.Network, plan)
	if err != nil {
		return engine.Check{
			Name: "firewall", Status: engine.Fail, Details: map[string]any{"image": image},
			Message: "the probe container did not report: " + err.Error(),
			Repair:  "hangar image build, then run hangar host check again",
		}
	}
	return firewallVerdict(plan, results, notProbed)
}

// runProbe runs the probe script in a container from image on network, with
// the pool's job limits, and always removes the container.
func (d *Docker) runProbe(ctx context.Context, image, network string, plan probePlan) ([]probeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, probeDeadline)
	defer cancel()
	planJSON, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	created, err := d.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:  image,
			Cmd:    []string{"python3", "-c", probeScript, string(planJSON)},
			Labels: map[string]string{labelProbe: d.cfg.Pool},
		},
		HostConfig: isolatedHostConfig(network, d.cfg.Limits),
	})
	if err != nil {
		return nil, d.failure(err, "creating the probe container from %s", image)
	}
	defer d.discard(ctx, created.ID)
	wait := d.client.ContainerWait(ctx, created.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := d.client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return nil, d.failure(err, "starting the probe container")
	}
	select {
	case result := <-wait.Result:
		stdout, stderr, err := d.probeLogs(ctx, created.ID)
		if err != nil {
			return nil, err
		}
		if result.StatusCode != 0 {
			return nil, fmt.Errorf("the probe exited with %d: %s", result.StatusCode, lastLine(stderr))
		}
		return parseProbeOutput(stdout)
	case err := <-wait.Error:
		return nil, d.failure(err, "waiting for the probe container")
	}
}

func (d *Docker) probeLogs(ctx context.Context, id string) (stdout, stderr []byte, err error) {
	logs, err := d.client.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return nil, nil, d.failure(err, "reading the probe's output")
	}
	defer logs.Close()
	var out, errOut bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &errOut, logs); err != nil {
		return nil, nil, d.failure(err, "reading the probe's output")
	}
	return out.Bytes(), errOut.Bytes(), nil
}

func lastLine(output []byte) string {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	return lines[len(lines)-1]
}
