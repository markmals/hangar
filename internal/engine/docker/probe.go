package docker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/markmals/hangar/internal/engine"
)

// probeOutcome is what one connection attempt from the probe container met.
type probeOutcome string

const (
	reached     probeOutcome = "reached"
	refused     probeOutcome = "refused"
	timedOut    probeOutcome = "timeout"
	unreachable probeOutcome = "unreachable"
	failed      probeOutcome = "failed"
)

// blocked reports whether the outcome shows the firewall stopped the packets.
// A refusal does not: the target itself answered.
func (o probeOutcome) blocked() bool { return o == timedOut || o == unreachable }

// probeTarget is a URL the probe must reach or an address it must not.
type probeTarget struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	Address string `json:"address,omitempty"`
	Port    int    `json:"port,omitempty"`
}

func (t probeTarget) endpoint() string {
	if t.URL != "" {
		return t.URL
	}
	return net.JoinHostPort(t.Address, strconv.Itoa(t.Port))
}

// probePlan is the probe script's input.
type probePlan struct {
	Reach   []probeTarget `json:"reach"`
	Block   []probeTarget `json:"block"`
	Timeout float64       `json:"timeout"`
}

type probeResult struct {
	Name    string       `json:"name"`
	Outcome probeOutcome `json:"outcome"`
	Detail  string       `json:"detail"`
}

// hostNetwork is the host's addresses that runners must not reach. An address
// the host does not have is the zero Addr.
type hostNetwork struct {
	Gateway netip.Addr
	LAN     netip.Addr
	Tailnet netip.Addr
}

const (
	// gatewayPort is where a home router most often listens: its web UI.
	gatewayPort = 80
	dnsPort     = 53
	sambaPort   = 445
	probeURL    = "https://api.github.com"
)

// probePlanFor plans the probe of host, and says what it cannot probe.
func probePlanFor(host hostNetwork, sshPort int) (probePlan, []string) {
	plan := probePlan{Reach: []probeTarget{{Name: "github", URL: probeURL}}, Timeout: 5}
	var notProbed []string
	block := func(name string, addr netip.Addr, port int) {
		plan.Block = append(plan.Block, probeTarget{Name: name, Address: addr.String(), Port: port})
	}
	if host.Gateway.IsValid() {
		block("gateway", host.Gateway, gatewayPort)
		// Most often the LAN's resolver; runners resolve names through public servers.
		block("gateway-dns", host.Gateway, dnsPort)
	} else {
		notProbed = append(notProbed, "the LAN gateway: this host has no default route")
	}
	if host.LAN.IsValid() {
		block("samba", host.LAN, sambaPort)
		block("ssh", host.LAN, sshPort)
	} else {
		notProbed = append(notProbed, "this host's LAN address: its default route's interface has none")
	}
	if host.Tailnet.IsValid() {
		block("tailnet", host.Tailnet, sshPort)
	} else {
		notProbed = append(notProbed, "the tailnet: this host has no address in 100.64.0.0/10")
	}
	return plan, notProbed
}

// parseProbeOutput reads the probe script's output: one JSON result a line.
func parseProbeOutput(out []byte) ([]probeResult, error) {
	var results []probeResult
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var result probeResult
		if err := json.Unmarshal([]byte(line), &result); err != nil {
			return nil, fmt.Errorf("probe output %q is not a result: %w", line, err)
		}
		switch result.Outcome {
		case reached, refused, timedOut, unreachable, failed:
		default:
			return nil, fmt.Errorf("probe result %q has an unknown outcome", line)
		}
		if result.Name == "" {
			return nil, fmt.Errorf("probe result %q names no target", line)
		}
		results = append(results, result)
	}
	return results, scanner.Err()
}

// firewallVerdict judges the probe's results against its plan.
func firewallVerdict(plan probePlan, results []probeResult, notProbed []string) engine.Check {
	byName := map[string]probeResult{}
	for _, r := range results {
		byName[r.Name] = r
	}
	var targets []map[string]any
	var leaks, unreached []string
	judge := func(target probeTarget, expect string) {
		result, ok := byName[target.Name]
		if !ok {
			result = probeResult{Name: target.Name, Outcome: failed, Detail: "the probe reported nothing"}
		}
		passed := result.Outcome == reached
		if expect == "block" {
			passed = result.Outcome.blocked()
		}
		targets = append(targets, map[string]any{
			"name": target.Name, "target": target.endpoint(), "expect": expect,
			"outcome": string(result.Outcome), "detail": result.Detail, "ok": passed,
		})
		summary := fmt.Sprintf("%s %s (%s)", target.Name, target.endpoint(), result.Outcome)
		switch {
		case passed:
		case expect == "block":
			leaks = append(leaks, summary)
		default:
			unreached = append(unreached, summary)
		}
	}
	for _, target := range plan.Reach {
		judge(target, "reach")
	}
	for _, target := range plan.Block {
		judge(target, "block")
	}
	check := engine.Check{Name: "firewall", Details: map[string]any{"targets": targets, "notProbed": notProbed}}
	return withFirewallStatus(check, leaks, unreached, notProbed)
}

func withFirewallStatus(check engine.Check, leaks, unreached, notProbed []string) engine.Check {
	var problems, repairs []string
	if len(unreached) > 0 {
		problems = append(problems, "runners cannot reach "+strings.Join(unreached, ", "))
		repairs = append(repairs, "check this host's internet access and DNS, then run hangar host check again")
	}
	if len(leaks) > 0 {
		problems = append(problems, "runners can reach "+strings.Join(leaks, ", "))
		repairs = append(repairs, "sudo systemctl restart hangar-firewall, then run hangar host check again")
	}
	switch {
	case len(problems) > 0:
		check.Status, check.Message, check.Repair = engine.Fail, strings.Join(problems, "; "), strings.Join(repairs, "; ")
	case len(notProbed) > 0:
		check.Status = engine.Warn
		check.Message = "runners resolve and reach api.github.com and nothing probed on the LAN or this host; not probed: " + strings.Join(notProbed, "; ")
		check.Repair = "connect this host to the network it is missing (for the tailnet, sudo tailscale up), then run hangar host check again"
	default:
		check.Status = engine.Pass
		check.Message = "runners resolve and reach api.github.com and not the LAN gateway (its web UI or DNS), Samba, hangar's SSH port or the tailnet"
	}
	return check
}
