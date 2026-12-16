package docker

import (
	"strings"
	"testing"

	"github.com/moby/moby/api/types/network"
)

func TestRunnerNetworkIsABridgeNamedForTheFirewallWithoutContainerTraffic(t *testing.T) {
	opts := networkCreateOptions("hangar0")
	if opts.Driver != "bridge" {
		t.Errorf("driver = %q, want bridge", opts.Driver)
	}
	if got := opts.Options[optionBridgeName]; got != "hangar0" {
		t.Errorf("bridge name = %q, want hangar0, the interface the nftables rules match", got)
	}
	if got := opts.Options[optionEnableICC]; got != "false" {
		t.Errorf("enable_icc = %q, want false so runners cannot reach each other", got)
	}
	if opts.Internal {
		t.Error("an internal network cannot reach GitHub")
	}
}

func inspected(driver string, options map[string]string) network.Inspect {
	return network.Inspect{Network: network.Network{Name: "hangar-runners", Driver: driver, Options: options}}
}

func TestNetworkMatchingTheRunnerSettingsHasNoProblems(t *testing.T) {
	n := inspected("bridge", map[string]string{optionBridgeName: "hangar0", optionEnableICC: "false"})
	if problems := networkProblems(n, "hangar0"); len(problems) != 0 {
		t.Fatalf("problems = %q, want none", problems)
	}
}

func TestNetworkWithOtherSettingsNamesEachProblem(t *testing.T) {
	for _, tc := range []struct {
		name    string
		network network.Inspect
		want    string
	}{
		{"driver", inspected("macvlan", map[string]string{optionBridgeName: "hangar0", optionEnableICC: "false"}), "driver macvlan"},
		{"bridge name", inspected("bridge", map[string]string{optionBridgeName: "br-1234", optionEnableICC: "false"}), "bridge br-1234"},
		{"no bridge name", inspected("bridge", map[string]string{optionEnableICC: "false"}), "bridge (generated)"},
		{"icc on", inspected("bridge", map[string]string{optionBridgeName: "hangar0", optionEnableICC: "true"}), "inter-container traffic allowed"},
		{"icc default", inspected("bridge", map[string]string{optionBridgeName: "hangar0"}), "inter-container traffic allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems := networkProblems(tc.network, "hangar0")
			if len(problems) != 1 || !strings.Contains(problems[0], tc.want) {
				t.Fatalf("problems = %q, want one naming %q", problems, tc.want)
			}
		})
	}
}

func TestNetworkWithICCDisabledAsZeroCountsAsDisabled(t *testing.T) {
	n := inspected("bridge", map[string]string{optionBridgeName: "hangar0", optionEnableICC: "0"})
	if problems := networkProblems(n, "hangar0"); len(problems) != 0 {
		t.Fatalf("problems = %q, want none", problems)
	}
}
