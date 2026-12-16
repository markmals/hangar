package docker

import (
	"context"
	"fmt"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/markmals/hangar/internal/engine"
	"github.com/moby/moby/client"
)

// dockerRepair is the repair for a Docker daemon the service cannot use.
const dockerRepair = "sudo systemctl start docker, and make sure the hangar user is in the docker group"

// CheckHost checks Docker, the runner network, the firewall and the runner
// image, in that order. It changes nothing but a probe container it removes.
func (d *Docker) CheckHost(ctx context.Context, targets engine.ProbeTargets) []engine.Check {
	engineCheck := d.checkEngine(ctx)
	if engineCheck.Status != engine.Pass {
		unchecked := func(name string) engine.Check {
			return engine.Check{Name: name, Status: engine.Fail, Message: "not checked: Docker does not answer", Repair: dockerRepair, Details: map[string]any{}}
		}
		return []engine.Check{engineCheck, unchecked("network"), unchecked("firewall"), unchecked("image")}
	}
	networkCheck := d.checkNetwork(ctx)
	img, imageCheck := d.checkImage(ctx)
	firewall := d.checkFirewall(ctx, networkCheck.Status == engine.Pass, img, targets)
	return []engine.Check{engineCheck, networkCheck, firewall, imageCheck}
}

func (d *Docker) checkEngine(ctx context.Context) engine.Check {
	version, err := d.client.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return engine.Check{
			Name: "engine", Status: engine.Fail, Repair: dockerRepair,
			Message: fmt.Sprintf("Docker does not answer at %s: %v", d.client.DaemonHost(), err),
			Details: map[string]any{"host": d.client.DaemonHost()},
		}
	}
	return engine.Check{
		Name: "engine", Status: engine.Pass,
		Message: fmt.Sprintf("Docker %s answers (API %s)", version.Version, d.client.ClientVersion()),
		Details: map[string]any{
			"host":       d.client.DaemonHost(),
			"version":    version.Version,
			"apiVersion": d.client.ClientVersion(),
			"os":         version.Os,
			"arch":       version.Arch,
		},
	}
}

func (d *Docker) checkNetwork(ctx context.Context) engine.Check {
	check := engine.Check{Name: "network", Details: map[string]any{"network": d.cfg.Network, "bridge": d.bridge}}
	inspected, err := d.client.NetworkInspect(ctx, d.cfg.Network, client.NetworkInspectOptions{})
	switch {
	case cerrdefs.IsNotFound(err):
		check.Status, check.Message = engine.Fail, fmt.Sprintf("the runner network %s does not exist", d.cfg.Network)
		check.Repair = "sudo systemctl restart hangar (the service creates the network when it starts)"
	case err != nil:
		check.Status, check.Message, check.Repair = engine.Fail, fmt.Sprintf("inspecting %s: %v", d.cfg.Network, err), dockerRepair
	default:
		problems := networkProblems(inspected.Network, d.bridge)
		if len(problems) > 0 {
			check.Status, check.Repair = engine.Fail, d.networkRepair()
			check.Message = fmt.Sprintf("the runner network %s has other settings: %s", d.cfg.Network, strings.Join(problems, "; "))
			check.Details["problems"] = problems
			break
		}
		check.Status = engine.Pass
		check.Message = fmt.Sprintf("%s is a bridge on %s without inter-container traffic", d.cfg.Network, d.bridge)
	}
	return check
}

func (d *Docker) checkImage(ctx context.Context) (*engine.Image, engine.Check) {
	check := engine.Check{Name: "image", Details: map[string]any{"repository": d.cfg.ImageRepository}}
	img, err := d.Current(ctx)
	switch {
	case err != nil:
		check.Status, check.Message, check.Repair = engine.Fail, "listing runner images: "+err.Error(), dockerRepair
	case img == nil:
		check.Status, check.Repair = engine.Warn, "hangar image build"
		check.Message = fmt.Sprintf("there is no runner image in %s yet, so no job can start", d.cfg.ImageRepository)
	default:
		check.Status = engine.Pass
		check.Message = fmt.Sprintf("%s (runner %s, built %s)", img.Reference, img.RunnerVersion, img.BuiltAt.Format(time.RFC3339))
		check.Details["reference"] = img.Reference
		check.Details["id"] = img.ID
		check.Details["runnerVersion"] = img.RunnerVersion
		check.Details["builtAt"] = img.BuiltAt.Format(time.RFC3339Nano)
	}
	return img, check
}
