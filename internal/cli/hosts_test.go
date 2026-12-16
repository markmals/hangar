package cli

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/sshserver/sshservertest"
)

func recorded(t *testing.T, env *testEnv) []string {
	t.Helper()
	list, err := hosts.Store{Dir: env.configDir}.Load()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, h := range list {
		names = append(names, h.Name)
	}
	return names
}

// startHost runs a service behind the SSH server without recording it.
func startHost(t *testing.T, env *testEnv) (*sshservertest.Running, string) {
	t.Helper()
	running := sshservertest.Start(t, sshservertest.NewKeys(env.identity(t)), handlerFor(newFake("tangerine")))
	key, _, _, _, err := gossh.ParseAuthorizedKey([]byte(running.HostKey()))
	if err != nil {
		t.Fatal(err)
	}
	return running, gossh.FingerprintSHA256(key)
}

func TestContextShowWithNoHostsSelectsNone(t *testing.T) {
	o := invoke(t, "context", "show")
	result := o.result(t)
	validateOutput(t, "context.show", o)
	if result["selected"] != nil || result["selection"] != "none" || len(result["hosts"].([]any)) != 0 {
		t.Errorf("context = %v", result)
	}
}

func TestContextShowReportsTheLocalServicesSSHIdentityOnly(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	env.serveSSH(t, "tangerine", newFake("tangerine"))
	env.vars["HANGAR_HOST"] = "tangerine"
	o := env.run(t, "context", "show")
	result := o.result(t)
	validateOutput(t, "context.show", o)
	if result["selected"] != "tangerine" || result["selection"] != "environment" {
		t.Errorf("selection = %v, %v", result["selected"], result["selection"])
	}
	list := result["hosts"].([]any)
	local, remote := list[0].(map[string]any), list[1].(map[string]any)
	if ssh, _ := local["ssh"].(map[string]any); local["reachable"] != true || ssh["hostKeyFingerprint"] != "SHA256:local" {
		t.Errorf("local = %v", local)
	}
	if remote["reachable"] != true || remote["ssh"] != nil || remote["version"] != "0.1.0-tangerine" {
		t.Errorf("tangerine = %v", remote)
	}
}

func TestContextShowWithSeveralHostsIsAmbiguous(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	env.recordDown(t, "tangerine")
	result := env.run(t, "context", "show").result(t)
	list := result["hosts"].([]any)
	if result["selection"] != "ambiguous" || result["selected"] != nil || list[1].(map[string]any)["reachable"] != false {
		t.Errorf("context = %v", result)
	}
}

func TestHostsAddRecordsTheHostAfterProvingTheConnection(t *testing.T) {
	env := newTestEnv(t)
	running, fingerprint := startHost(t, env)
	o := env.run(t, "hosts", "add", "tangerine", "--address", running.Address, "--port", strconv.Itoa(running.Port), "--fingerprint", fingerprint)
	result := o.result(t)
	validateOutput(t, "hosts.add", o)
	host := result["host"].(map[string]any)
	if result["outcome"] != "added" || host["hostKeyFingerprint"] != fingerprint || len(result["caveats"].([]any)) != 0 {
		t.Errorf("receipt = %v", result)
	}
	if got := recorded(t, env); !slices.Equal(got, []string{"tangerine"}) {
		t.Errorf("recorded %v", got)
	}
	again := env.run(t, "hosts", "add", "tangerine", "--address", running.Address, "--port", strconv.Itoa(running.Port)).result(t)
	if again["outcome"] != "already-added" {
		t.Errorf("second add = %v", again)
	}
}

func TestHostsAddWithoutAFingerprintSaysToCompareIt(t *testing.T) {
	env := newTestEnv(t)
	running, fingerprint := startHost(t, env)
	result := env.run(t, "hosts", "add", "tangerine", "--address", running.Address, "--port", strconv.Itoa(running.Port), "--dry-run").result(t)
	caveats, _ := result["caveats"].([]any)
	if len(caveats) != 1 || !strings.Contains(caveats[0].(string), fingerprint) {
		t.Errorf("caveats = %v", caveats)
	}
	if got := recorded(t, env); len(got) != 0 {
		t.Errorf("a dry run recorded %v", got)
	}
}

func TestHostsAddRefusesAHostKeyThatDiffersFromTheFingerprint(t *testing.T) {
	env := newTestEnv(t)
	running, _ := startHost(t, env)
	failed := env.run(t, "hosts", "add", "tangerine", "--address", running.Address, "--port", strconv.Itoa(running.Port),
		"--fingerprint", "SHA256:Zx0c9V8b7N6m5L4k3J2h1G0f9D8s7A6p5O4i3U2y1T0").failure(t, failure.PreconditionFailed)
	if failed.Details["reason"] != "host-key-mismatch" {
		t.Errorf("details = %v", failed.Details)
	}
	if got := recorded(t, env); len(got) != 0 {
		t.Errorf("recorded %v", got)
	}
}

func TestHostsAddWithAnotherAddressThanRecordedIsAConflict(t *testing.T) {
	env := newTestEnv(t)
	env.recordDown(t, "tangerine")
	env.run(t, "hosts", "add", "tangerine", "--address", "tangerine.local").failure(t, failure.Conflict)
}

func TestHostsAddRefusesTheNameLocal(t *testing.T) {
	invoke(t, "hosts", "add", "local", "--address", "tangerine").failure(t, failure.InvalidArgument)
}

func TestHostsListReportsEachHostAndWhetherItAnswers(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	env.recordDown(t, "tangerine")
	o := env.run(t, "hosts", "list")
	result := o.result(t)
	validateOutput(t, "hosts.list", o)
	list := items(t, result)
	if len(list) != 2 || list[0]["kind"] != "local" || list[0]["reachable"] != true || list[1]["reachable"] != false || list[1]["hostKeyFingerprint"] == nil {
		t.Errorf("hosts = %v", list)
	}
}

func TestHostsGetOfAnUnknownHostIsNotFound(t *testing.T) {
	invoke(t, "hosts", "get", "tangerine").failure(t, failure.NotFound)
}

func TestHostsRemoveForgetsTheHost(t *testing.T) {
	env := newTestEnv(t)
	env.recordDown(t, "tangerine")
	if dry := env.run(t, "hosts", "remove", "tangerine", "--dry-run").result(t); dry["outcome"] != "removed" || len(recorded(t, env)) != 1 {
		t.Errorf("dry run = %v, recorded %v", dry, recorded(t, env))
	}
	o := env.run(t, "hosts", "remove", "tangerine")
	o.result(t)
	validateOutput(t, "hosts.remove", o)
	if got := recorded(t, env); len(got) != 0 {
		t.Errorf("still recorded %v", got)
	}
	env.run(t, "hosts", "remove", "tangerine").failure(t, failure.NotFound)
}

func TestHostsRemoveOfLocalIsNotFound(t *testing.T) {
	invoke(t, "hosts", "remove", "local").failure(t, failure.NotFound)
}
