package cli

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
)

func job(id int64) api.Job {
	return api.Job{Id: id, Repository: "markmals/ref", Workflow: "CI", WorkflowRef: "markmals/ref/.github/workflows/ci.yml@refs/heads/main",
		Job: "Check", State: api.Running, AcquiredAt: time.Date(2026, 12, 16, 18, 10, 2, 0, time.UTC)}
}

func hostsOf(t *testing.T, result map[string]any) []any {
	t.Helper()
	var labels []any
	for _, item := range items(t, result) {
		labels = append(labels, item["host"])
	}
	return labels
}

func TestFanoutReadLabelsEachItemWithItsHost(t *testing.T) {
	env := newTestEnv(t)
	local := newFake("local")
	local.jobs = []api.Job{job(1), job(2)}
	env.serveLocal(t, local)
	o := env.run(t, "jobs", "list")
	result := o.result(t)
	validateOutput(t, "jobs.list", o)
	if got := hostsOf(t, result); !slices.Equal(got, []any{"local", "local"}) {
		t.Errorf("hosts = %v", got)
	}
	if result["partial"] != false || result["hasMore"] != false || result["nextCursor"] != nil {
		t.Errorf("result = %v", result)
	}
}

func TestFanoutReadAsksEveryKnownHost(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	env.serveSSH(t, "tangerine", newFake("tangerine"))
	o := env.run(t, "service", "status")
	result := o.result(t)
	validateOutput(t, "service.status", o)
	if got := hostsOf(t, result); !slices.Equal(got, []any{"local", "tangerine"}) {
		t.Errorf("hosts = %v", got)
	}
	if got := items(t, result)[1]["version"]; got != "0.1.0-tangerine" {
		t.Errorf("tangerine's item came from %v", got)
	}
}

func TestFanoutReadWithAHostDownIsPartialAndExitsZero(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	env.recordDown(t, "tangerine")
	o := env.run(t, "repos", "get", "markmals/ref")
	result := o.result(t)
	validateOutput(t, "repos.get", o)
	if got := hostsOf(t, result); !slices.Equal(got, []any{"local"}) {
		t.Errorf("hosts = %v", got)
	}
	unreachable, _ := result["unreachable"].([]any)
	if result["partial"] != true || len(unreachable) != 1 {
		t.Fatalf("result = %v", result)
	}
	down := unreachable[0].(map[string]any)
	if down["host"] != "tangerine" || down["error"].(map[string]any)["code"] != string(failure.Unavailable) {
		t.Errorf("unreachable = %v", down)
	}
}

func TestFanoutReadThatNoHostAnswersFailsWithTheHostsError(t *testing.T) {
	env := newTestEnv(t)
	env.recordDown(t, "tangerine")
	env.run(t, "jobs", "list").failure(t, failure.Unavailable)
}

func TestFanoutCursorResumesEachHostWhereItStopped(t *testing.T) {
	env := newTestEnv(t)
	local := newFake("local")
	local.jobs = []api.Job{job(1), job(2), job(3)}
	env.serveLocal(t, local)
	first := env.run(t, "jobs", "list", "--limit", "2").result(t)
	cursor, _ := first["nextCursor"].(string)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if first["hasMore"] != true || err != nil || string(raw) != `{"local":"2"}` {
		t.Fatalf("first page = %v (cursor %s)", first, raw)
	}
	second := env.run(t, "jobs", "list", "--limit", "2", "--cursor", cursor).result(t)
	if got := items(t, second); len(got) != 1 || got[0]["id"] != float64(3) || second["hasMore"] != false {
		t.Errorf("second page = %v", second)
	}
}

func TestACursorFromAnotherCommandIsAUsageError(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	env.run(t, "jobs", "list", "--cursor", "not-a-cursor").failure(t, failure.InvalidArgument)
}

func TestHostMutationLabelsItsReceiptWithTheHost(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	o := env.run(t, "repos", "enable", "markmals/ref", "--dry-run")
	result := o.result(t)
	validateOutput(t, "repos.enable", o)
	if result["host"] != "local" || result["dryRun"] != true {
		t.Errorf("receipt = %v", result)
	}
}

func TestMutationWithTwoHostsAndNoneNamedListsBoth(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	env.recordDown(t, "tangerine")
	failed := env.run(t, "repos", "enable", "markmals/ref").failure(t, failure.InvalidArgument)
	for _, name := range []string{"local", "tangerine"} {
		if !strings.Contains(failed.Message, name) {
			t.Errorf("message %q does not list %s", failed.Message, name)
		}
	}
}

func TestMutationRunsOnTheHostNamedInTheEnvironment(t *testing.T) {
	env := newTestEnv(t)
	env.serveLocal(t, newFake("local"))
	env.serveSSH(t, "tangerine", newFake("tangerine"))
	env.vars["HANGAR_HOST"] = "tangerine"
	if got := env.run(t, "repos", "enable", "markmals/ref").result(t)["host"]; got != "tangerine" {
		t.Errorf("host = %v", got)
	}
}

func TestServiceFailurePassesThroughWithItsExitStatus(t *testing.T) {
	env := newTestEnv(t)
	fake := newFake("local")
	fake.refusal = failure.New(failure.Conflict, "LINUX_RUNNER is already ubuntu-latest").With("variable", "LINUX_RUNNER").With("value", "ubuntu-latest")
	env.serveLocal(t, fake)
	failed := env.run(t, "repos", "enable", "markmals/ref").failure(t, failure.Conflict)
	if failed.Message != fake.refusal.Message || failed.Details["value"] != "ubuntu-latest" {
		t.Errorf("failure = %+v", failed)
	}
}

func drainingReceipt() api.DisableReceipt {
	return api.DisableReceipt{
		Target: "markmals/ref", Outcome: api.DisableReceiptOutcomeDraining,
		ScaleSet: &api.ScaleSetRef{Id: new(41), Name: "tangerine"}, Variable: api.VariableRef{Name: "LINUX_RUNNER"},
		Jobs: &api.JobCounts{Assigned: 1, Running: 1}, Changes: []api.Change{{Action: api.DeleteVariable, Detail: "delete LINUX_RUNNER"}},
		Caveats: []string{"1 assigned job still runs on the pool"}, Actor: api.Actor{Type: api.UnixUser, Name: "orion"},
	}
}

func TestReposDisableWaitReturnsOnceTheRepositoryIsOut(t *testing.T) {
	env := newTestEnv(t)
	fake := newFake("local")
	fake.disable = drainingReceipt()
	fake.states = []api.RepositoryEnrollment{api.RepositoryEnrollmentDraining, api.RepositoryEnrollmentDraining, api.RepositoryEnrollmentNotEnrolled}
	env.serveLocal(t, fake)
	o := env.run(t, "repos", "disable", "markmals/ref", "--wait")
	result := o.result(t)
	validateOutput(t, "repos.disable", o)
	if result["outcome"] != "disabled" || result["scaleSet"] != nil || result["host"] != "local" {
		t.Errorf("receipt = %v", result)
	}
	changes, _ := result["changes"].([]any)
	if len(changes) != 2 || changes[1].(map[string]any)["detail"] != "delete scale set 41" {
		t.Errorf("changes = %v", changes)
	}
	if fake.reads != 3 {
		t.Errorf("read the repository %d times, want 3", fake.reads)
	}
}

func TestReposDisableWaitTimesOutWithTheLastState(t *testing.T) {
	env := newTestEnv(t)
	fake := newFake("local")
	fake.disable = drainingReceipt()
	fake.states = []api.RepositoryEnrollment{api.RepositoryEnrollmentDraining}
	env.serveLocal(t, fake)
	failed := env.run(t, "repos", "disable", "markmals/ref", "--wait", "--timeout", "30ms").failure(t, failure.Timeout)
	state, _ := failed.Details["repository"].(map[string]any)
	if state["enrollment"] != "draining" || failed.Details["host"] != "local" {
		t.Errorf("details = %v", failed.Details)
	}
}

func TestReposDisableWithoutWaitReportsTheDrain(t *testing.T) {
	env := newTestEnv(t)
	fake := newFake("local")
	fake.disable = drainingReceipt()
	env.serveLocal(t, fake)
	if got := env.run(t, "repos", "disable", "markmals/ref").result(t)["outcome"]; got != "draining" || fake.reads != 0 {
		t.Errorf("outcome %v after %d reads", got, fake.reads)
	}
}

func TestKeysAddSendsTheKeyThroughTheLocalSocket(t *testing.T) {
	env := newTestEnv(t)
	fake := newFake("local")
	env.serveLocal(t, fake)
	env.stdin = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHfj mark@mac\n"
	o := env.run(t, "keys", "add", "mark-mac", "--public-key", "-")
	o.result(t)
	validateOutput(t, "keys.add", o)
	if len(fake.addedKeys) != 1 || fake.addedKeys[0] != (api.KeyAdd{Name: "mark-mac", PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHfj mark@mac"}) {
		t.Errorf("added %v", fake.addedKeys)
	}
}
