package docker

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/markmals/hangar/internal/engine"
)

func TestProbeOutputIsOneResultPerLine(t *testing.T) {
	out := `{"name":"github","outcome":"reached","detail":"HTTP 200"}

{"name":"samba","outcome":"timeout","detail":"timed out"}
`
	results, err := parseProbeOutput([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := []probeResult{
		{Name: "github", Outcome: reached, Detail: "HTTP 200"},
		{Name: "samba", Outcome: timedOut, Detail: "timed out"},
	}
	if len(results) != len(want) || results[0] != want[0] || results[1] != want[1] {
		t.Fatalf("results = %+v, want %+v", results, want)
	}
}

func TestProbeOutputThatIsNotAResultIsAnError(t *testing.T) {
	for _, out := range []string{
		"Traceback (most recent call last):\n",
		`{"name":"samba","outcome":"maybe","detail":""}`,
		`{"outcome":"reached"}`,
	} {
		if _, err := parseProbeOutput([]byte(out)); err == nil {
			t.Errorf("parsed %q, want an error", out)
		}
	}
}

func TestOnlyATimeoutOrAnUnreachableTargetCountsAsBlocked(t *testing.T) {
	for outcome, blocked := range map[probeOutcome]bool{
		timedOut:    true,
		unreachable: true,
		refused:     false,
		reached:     false,
		failed:      false,
	} {
		if got := outcome.blocked(); got != blocked {
			t.Errorf("%s blocked = %v, want %v", outcome, got, blocked)
		}
	}
}

var tangerine = hostNetwork{
	Gateway: netip.MustParseAddr("192.168.1.1"),
	LAN:     netip.MustParseAddr("192.168.1.10"),
	Tailnet: netip.MustParseAddr("100.101.102.103"),
}

func TestProbePlanReachesGitHubAndBlocksTheHostsAddresses(t *testing.T) {
	plan, notProbed := probePlanFor(tangerine, 2222)
	if len(notProbed) != 0 {
		t.Fatalf("not probed = %q, want everything probed", notProbed)
	}
	if len(plan.Reach) != 1 || plan.Reach[0].URL != "https://api.github.com" {
		t.Fatalf("reach = %+v, want https://api.github.com", plan.Reach)
	}
	want := map[string]string{
		"gateway":     "192.168.1.1:80",
		"gateway-dns": "192.168.1.1:53",
		"samba":       "192.168.1.10:445",
		"ssh":         "192.168.1.10:2222",
		"tailnet":     "100.101.102.103:2222",
	}
	if len(plan.Block) != len(want) {
		t.Fatalf("block = %+v, want %v", plan.Block, want)
	}
	for _, target := range plan.Block {
		if want[target.Name] != target.endpoint() {
			t.Errorf("%s = %s, want %s", target.Name, target.endpoint(), want[target.Name])
		}
	}
}

func TestProbePlanSaysWhatItCouldNotProbe(t *testing.T) {
	plan, notProbed := probePlanFor(hostNetwork{Gateway: tangerine.Gateway, LAN: tangerine.LAN}, 2222)
	if len(plan.Block) != 4 {
		t.Errorf("block = %+v, want gateway, gateway-dns, samba and ssh", plan.Block)
	}
	if len(notProbed) != 1 || !strings.Contains(notProbed[0], "tailnet") {
		t.Fatalf("not probed = %q, want the tailnet named", notProbed)
	}
}

func allBlocked(plan probePlan) []probeResult {
	results := []probeResult{{Name: "github", Outcome: reached, Detail: "HTTP 200"}}
	for _, target := range plan.Block {
		results = append(results, probeResult{Name: target.Name, Outcome: timedOut, Detail: "timed out"})
	}
	return results
}

func withOutcome(results []probeResult, name string, outcome probeOutcome) []probeResult {
	for i := range results {
		if results[i].Name == name {
			results[i].Outcome = outcome
		}
	}
	return results
}

func TestFirewallPassesWhenGitHubIsReachedAndEveryTargetIsBlocked(t *testing.T) {
	plan, _ := probePlanFor(tangerine, 2222)
	check := firewallVerdict(plan, allBlocked(plan), nil)
	if check.Name != "firewall" || check.Status != engine.Pass {
		t.Fatalf("check = %+v, want firewall pass", check)
	}
	if check.Repair != "" {
		t.Errorf("repair = %q, want none for a pass", check.Repair)
	}
}

func TestFirewallFailsWhenATargetRefusesTheConnection(t *testing.T) {
	plan, _ := probePlanFor(tangerine, 2222)
	check := firewallVerdict(plan, withOutcome(allBlocked(plan), "samba", refused), nil)
	if check.Status != engine.Fail || !strings.Contains(check.Message, "samba") {
		t.Fatalf("check = %+v, want a failure naming samba", check)
	}
	if !strings.Contains(check.Repair, "hangar-firewall") {
		t.Errorf("repair = %q, want the firewall service restarted", check.Repair)
	}
	targets := check.Details["targets"].([]map[string]any)
	for _, target := range targets {
		if target["name"] == "samba" && target["ok"] != false {
			t.Errorf("samba = %v, want not ok", target)
		}
	}
}

func TestFirewallFailsWhenTheGatewaysDNSAnswers(t *testing.T) {
	plan, _ := probePlanFor(tangerine, 2222)
	for _, outcome := range []probeOutcome{reached, refused} {
		check := firewallVerdict(plan, withOutcome(allBlocked(plan), "gateway-dns", outcome), nil)
		if check.Status != engine.Fail || !strings.Contains(check.Message, "gateway-dns 192.168.1.1:53") {
			t.Errorf("gateway DNS %s: check = %+v, want a failure naming the gateway's DNS port", outcome, check)
		}
	}
}

func TestFirewallFailsWhenGitHubIsNotReached(t *testing.T) {
	plan, _ := probePlanFor(tangerine, 2222)
	check := firewallVerdict(plan, withOutcome(allBlocked(plan), "github", timedOut), nil)
	if check.Status != engine.Fail || !strings.Contains(check.Message, "api.github.com") {
		t.Fatalf("check = %+v, want a failure naming api.github.com", check)
	}
	if !strings.Contains(check.Repair, "internet") {
		t.Errorf("repair = %q, want the host's internet access checked", check.Repair)
	}
}

func TestFirewallFailsWhenTheProbeReportsNothingForATarget(t *testing.T) {
	plan, _ := probePlanFor(tangerine, 2222)
	results := allBlocked(plan)
	check := firewallVerdict(plan, results[:len(results)-1], nil)
	if check.Status != engine.Fail || check.Repair == "" {
		t.Fatalf("check = %+v, want a failure with a repair", check)
	}
}

func TestFirewallWarnsWhenATargetCouldNotBeProbed(t *testing.T) {
	host := hostNetwork{Gateway: tangerine.Gateway, LAN: tangerine.LAN}
	plan, notProbed := probePlanFor(host, 2222)
	check := firewallVerdict(plan, allBlocked(plan), notProbed)
	if check.Status != engine.Warn || !strings.Contains(check.Message, "tailnet") || check.Repair == "" {
		t.Fatalf("check = %+v, want a warning naming the tailnet with a repair", check)
	}
}
