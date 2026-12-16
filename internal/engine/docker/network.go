package docker

import (
	"context"
	"fmt"
	"strconv"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/markmals/hangar/internal/failure"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

const (
	optionBridgeName = "com.docker.network.bridge.name"
	optionEnableICC  = "com.docker.network.bridge.enable_icc"
)

// networkCreateOptions describes the runner network: a bridge with a fixed
// interface name, so the nftables rules can match it, and without traffic
// between containers, so one job cannot reach another.
func networkCreateOptions(bridge string) client.NetworkCreateOptions {
	return client.NetworkCreateOptions{
		Driver: "bridge",
		Options: map[string]string{
			optionBridgeName: bridge,
			optionEnableICC:  "false",
		},
	}
}

// networkProblems lists how n differs from the runner network's settings.
func networkProblems(n network.Inspect, bridge string) []string {
	var problems []string
	if n.Driver != "bridge" {
		problems = append(problems, fmt.Sprintf("driver %s, want bridge", n.Driver))
	}
	if name := n.Options[optionBridgeName]; name != bridge {
		if name == "" {
			name = "(generated)"
		}
		problems = append(problems, fmt.Sprintf("bridge %s, want %s", name, bridge))
	}
	if icc, err := strconv.ParseBool(n.Options[optionEnableICC]); err != nil || icc {
		problems = append(problems, "inter-container traffic allowed, want enable_icc=false")
	}
	return problems
}

// ensureNetwork creates the runner network, or checks the one that exists.
func (d *Docker) ensureNetwork(ctx context.Context) error {
	inspected, err := d.client.NetworkInspect(ctx, d.cfg.Network, client.NetworkInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		_, err = d.client.NetworkCreate(ctx, d.cfg.Network, networkCreateOptions(d.bridge))
		if err == nil || !cerrdefs.IsConflict(err) {
			return d.wrapNetwork(err, "creating")
		}
		// Another process created it first; check what it created.
		inspected, err = d.client.NetworkInspect(ctx, d.cfg.Network, client.NetworkInspectOptions{})
	}
	if err != nil {
		return d.wrapNetwork(err, "inspecting")
	}
	if problems := networkProblems(inspected.Network, d.bridge); len(problems) > 0 {
		return d.misconfiguredNetwork(problems)
	}
	return nil
}

func (d *Docker) wrapNetwork(err error, action string) error {
	if err == nil {
		return nil
	}
	return d.failure(err, "%s the runner network %s", action, d.cfg.Network)
}

func (d *Docker) misconfiguredNetwork(problems []string) error {
	return failure.New(failure.PreconditionFailed,
		"the runner network %s exists with other settings: the firewall would not isolate runners", d.cfg.Network).
		With("network", d.cfg.Network).
		With("problems", problems).
		Suggest(d.networkRepair())
}

// networkRepair removes the network so the service recreates it at startup.
func (d *Docker) networkRepair() string {
	return fmt.Sprintf("docker network rm %s && sudo systemctl restart hangar", d.cfg.Network)
}
