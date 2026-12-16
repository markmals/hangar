package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/buildinfo"
)

func TestUnknownPathsAreNotFoundEnvelopes(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	for _, request := range []struct{ method, target string }{
		{http.MethodGet, "/v2/repos"},
		{http.MethodGet, "/"},
		{http.MethodGet, "/v1/repos/markmals/ref/extra/path"},
		{http.MethodPost, "/v1/jobs"},
	} {
		failed := h.fail(request.method, request.target, orion, nil, "NOT_FOUND", http.StatusNotFound)
		if failed.Retryable || failed.Suggestions == nil || failed.Details == nil {
			t.Fatalf("%s %s = %+v", request.method, request.target, failed)
		}
	}
}

func TestBadParametersAreInvalidArgumentEnvelopes(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	for _, request := range []struct{ method, target string }{
		{http.MethodGet, "/v1/jobs?limit=many"},
		{http.MethodGet, "/v1/jobs?limit=0"},
		{http.MethodGet, "/v1/jobs?limit=101"},
		{http.MethodGet, "/v1/jobs?cursor=not-a-cursor"},
		{http.MethodGet, "/v1/repos?enrolled=maybe"},
		{http.MethodGet, "/v1/repos?cursor=%7B"},
		{http.MethodGet, "/v1/keys?limit=-1"},
		{http.MethodPost, "/v1/repos/markmals/ref/enable?dryRun=perhaps"},
		{http.MethodPost, "/v1/repos/mark%20mals/ref/enable"},
		{http.MethodGet, "/v1/repos/markmals/re%3Bf"},
		{http.MethodDelete, "/v1/keys/Not_A_Name"},
	} {
		h.fail(request.method, request.target, orion, nil, "INVALID_ARGUMENT", http.StatusBadRequest)
	}
	for target, parameter := range map[string]string{"/v1/jobs?limit=many": "limit", "/v1/repos?enrolled=maybe": "enrolled"} {
		if failed := h.fail(http.MethodGet, target, orion, nil, "INVALID_ARGUMENT", http.StatusBadRequest); failed.Details["parameter"] != parameter {
			t.Fatalf("%s details = %v, want parameter %s", target, failed.Details, parameter)
		}
	}
	if mutations := h.gh.mutations(); len(mutations) > 0 {
		t.Fatalf("GitHub changed: %+v", mutations)
	}
}

func TestAMalformedBodyIsAnInvalidArgumentEnvelope(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	h.fail(http.MethodPost, "/v1/keys", orion, "not an object", "INVALID_ARGUMENT", http.StatusBadRequest)
}

func TestInfoReportsVersionsPoolAndSSHIdentity(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	var info api.ServiceInfo
	h.ok(http.MethodGet, "/info", orion, nil, &info)

	if info.Version != buildinfo.Version || info.ApiVersion != buildinfo.APIVersion || info.Ssh.HostKeyFingerprint != "SHA256:host" {
		t.Fatalf("info = %+v", info)
	}
	want := api.Pool{Label: "tangerine", Variable: "LINUX_RUNNER", Engine: "docker", Slots: 2,
		Limits: api.Limits{MemoryBytes: 6 << 30, Cpus: 10, Processes: 4096, JobTimeoutSeconds: 21600}}
	if info.Pool != want {
		t.Fatalf("pool = %+v", info.Pool)
	}
}

func TestHostCheckCombinesEngineAndServiceChecks(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.waitPolling("markmals/ref", 2)

	var check api.HostCheck
	h.ok(http.MethodGet, "/v1/host/check", orion, nil, &check)

	names := map[api.CheckName]api.Check{}
	for _, c := range check.Checks {
		names[c.Name] = c
	}
	if check.Status != "pass" || len(check.Checks) != 4 {
		t.Fatalf("check = %+v", check)
	}
	if names["firewall"].Message != "the probe could not reach port 2222" || names["credential"].Status != "pass" ||
		names["service"].Message != "1 session connected" {
		t.Fatalf("checks = %+v", check.Checks)
	}
}

func TestStatusReportsSlotsInUseAndTheImage(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	h.waitLive("markmals/ref", 1)

	status := h.status()

	if status.Slots != (api.Slots{Total: 2, Used: 1}) || status.Image == nil || status.Image.Reference != "hangar-runner:2.330.0" {
		t.Fatalf("status = %+v", status)
	}
	if len(status.Sessions) != 1 || status.Sessions[0].State != "connected" || status.Sessions[0].Enrollment != "enabled" {
		t.Fatalf("sessions = %+v", status.Sessions)
	}
}

func TestReceiptsCarryTheActorAndEveryChangeIsRecordedWithIt(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	enabled := h.enable("markmals/ref", markMac)
	disabled := h.disable("markmals/ref", orion)

	if enabled.Actor != (api.Actor{Type: "ssh-key", Name: "mark-mac"}) || disabled.Actor != (api.Actor{Type: "unix-user", Name: "orion"}) {
		t.Fatalf("actors = %+v, %+v", enabled.Actor, disabled.Actor)
	}
	changes, err := h.store.Changes(context.Background())
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	want := []struct {
		action, actor string
	}{
		{"create-scale-set", "mark-mac"}, {"open-session", "mark-mac"}, {"set-variable", "mark-mac"},
		{"delete-variable", "orion"}, {"delete-scale-set", "orion"},
	}
	if len(changes) != len(want) {
		t.Fatalf("changes = %+v", changes)
	}
	for i, w := range want {
		if changes[i].Action != w.action || changes[i].Actor.Name != w.actor || changes[i].Target != "markmals/ref" {
			t.Fatalf("change %d = %+v, want %s by %s", i, changes[i], w.action, w.actor)
		}
	}
}

func TestAMutationWithoutAnActorIsRefused(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	var envelope api.ErrorEnvelope
	if status := h.do(http.MethodPost, "/v1/repos/markmals/ref/enable", nil, nil, &envelope); status != http.StatusInternalServerError {
		t.Fatalf("status = %d %+v", status, envelope)
	}
	if mutations := h.gh.mutations(); len(mutations) > 0 {
		t.Fatalf("GitHub changed: %+v", mutations)
	}
}
