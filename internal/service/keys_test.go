package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/api"
)

func newKey(t *testing.T, comment string) (gossh.PublicKey, string) {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	key, err := gossh.NewPublicKey(public)
	if err != nil {
		t.Fatalf("NewPublicKey: %v", err)
	}
	line := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(key))) + " " + comment
	return key, line
}

func (h *harness) addKey(name, line string) api.KeyReceipt {
	h.t.Helper()
	var receipt api.KeyReceipt
	h.ok(http.MethodPost, "/v1/keys", orion, api.KeyAdd{Name: name, PublicKey: line}, &receipt)
	return receipt
}

func TestKeysAreRefusedOverSSH(t *testing.T) {
	h := newTestHarness(t)
	_, line := newKey(t, "mark@mac")
	h.start()

	requests := []struct{ method, target string }{
		{http.MethodGet, "/v1/keys"},
		{http.MethodPost, "/v1/keys"},
		{http.MethodDelete, "/v1/keys/mark-mac"},
	}
	for _, request := range requests {
		failed := h.fail(request.method, request.target, markMac, api.KeyAdd{Name: "agent", PublicKey: line}, "PRECONDITION_FAILED", http.StatusPreconditionFailed)
		if failed.Details["reason"] != "local-socket-only" {
			t.Fatalf("%s %s details = %v", request.method, request.target, failed.Details)
		}
	}
	if _, found := h.svc.Authorize(context.Background(), mustParse(t, line)); found {
		t.Fatal("a key added over SSH was authorized")
	}
}

func mustParse(t *testing.T, line string) gossh.PublicKey {
	t.Helper()
	key, _, _, _, err := gossh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		t.Fatalf("ParseAuthorizedKey: %v", err)
	}
	return key
}

func TestAnAddedKeyIsAuthorizedUnderItsName(t *testing.T) {
	h := newTestHarness(t)
	key, line := newKey(t, "mark@mac")
	other, _ := newKey(t, "other")
	h.start()

	receipt := h.addKey("mark-mac", line)

	if receipt.Outcome != "added" || receipt.Target != "mark-mac" || receipt.Actor.Name != "orion" || receipt.Actor.Type != "unix-user" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if receipt.Key.Type != "ssh-ed25519" || receipt.Key.Comment != "mark@mac" || receipt.Key.Fingerprint != gossh.FingerprintSHA256(key) {
		t.Fatalf("key = %+v", receipt.Key)
	}
	if !sameActions(receipt.Changes, "add-key") || receipt.Changes[0].Detail != "authorize mark-mac ("+gossh.FingerprintSHA256(key)+")" {
		t.Fatalf("changes = %+v", receipt.Changes)
	}
	if name, ok := h.svc.Authorize(context.Background(), key); !ok || name != "mark-mac" {
		t.Fatalf("Authorize = %q, %v", name, ok)
	}
	if _, ok := h.svc.Authorize(context.Background(), other); ok {
		t.Fatal("an unknown key was authorized")
	}
	var page api.KeyPage
	h.ok(http.MethodGet, "/v1/keys", orion, nil, &page)
	if len(page.Items) != 1 || page.Items[0].Name != "mark-mac" || page.HasMore {
		t.Fatalf("keys = %+v", page)
	}
}

func TestAddingTheSameKeyUnderTheSameNameAgainReportsAlreadyAdded(t *testing.T) {
	h := newTestHarness(t)
	_, line := newKey(t, "mark@mac")
	h.start()
	h.addKey("mark-mac", line)

	again := h.addKey("mark-mac", line)

	if again.Outcome != "already-added" || len(again.Changes) != 0 {
		t.Fatalf("receipt = %+v", again)
	}
}

func TestKeyNameAndKeyConflicts(t *testing.T) {
	h := newTestHarness(t)
	_, line := newKey(t, "mark@mac")
	_, otherLine := newKey(t, "other")
	h.start()
	h.addKey("mark-mac", line)

	sameName := h.fail(http.MethodPost, "/v1/keys", orion, api.KeyAdd{Name: "mark-mac", PublicKey: otherLine}, "CONFLICT", http.StatusConflict)
	sameKey := h.fail(http.MethodPost, "/v1/keys", orion, api.KeyAdd{Name: "agent", PublicKey: line}, "CONFLICT", http.StatusConflict)

	if sameName.Details["name"] != "mark-mac" || sameKey.Details["name"] != "mark-mac" {
		t.Fatalf("details = %v, %v", sameName.Details, sameKey.Details)
	}
}

func TestARemovedKeyIsRefused(t *testing.T) {
	h := newTestHarness(t)
	key, line := newKey(t, "mark@mac")
	h.start()
	h.addKey("mark-mac", line)

	var receipt api.KeyReceipt
	h.ok(http.MethodDelete, "/v1/keys/mark-mac", orion, nil, &receipt)

	if receipt.Outcome != "removed" || !sameActions(receipt.Changes, "remove-key") || receipt.Key.Name != "mark-mac" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if _, ok := h.svc.Authorize(context.Background(), key); ok {
		t.Fatal("a removed key was authorized")
	}
	h.fail(http.MethodDelete, "/v1/keys/mark-mac", orion, nil, "NOT_FOUND", http.StatusNotFound)
}

func TestKeyDryRunsChangeNothing(t *testing.T) {
	h := newTestHarness(t)
	key, line := newKey(t, "mark@mac")
	h.start()

	var added api.KeyReceipt
	h.ok(http.MethodPost, "/v1/keys?dryRun=true", orion, api.KeyAdd{Name: "mark-mac", PublicKey: line}, &added)
	if !added.DryRun || added.Outcome != "added" {
		t.Fatalf("receipt = %+v", added)
	}
	if _, ok := h.svc.Authorize(context.Background(), key); ok {
		t.Fatal("a dry run authorized the key")
	}

	h.addKey("mark-mac", line)
	var removed api.KeyReceipt
	h.ok(http.MethodDelete, "/v1/keys/mark-mac?dryRun=true", orion, nil, &removed)
	if !removed.DryRun || removed.Outcome != "removed" {
		t.Fatalf("receipt = %+v", removed)
	}
	if _, ok := h.svc.Authorize(context.Background(), key); !ok {
		t.Fatal("a dry run removed the key")
	}
}

func TestAddKeyRefusesInvalidNamesAndKeys(t *testing.T) {
	h := newTestHarness(t)
	_, line := newKey(t, "mark@mac")
	_, second := newKey(t, "second")
	h.start()

	for _, body := range []api.KeyAdd{
		{Name: "Mark Mac", PublicKey: line},
		{Name: "mark-mac", PublicKey: "not a key"},
		{Name: "mark-mac", PublicKey: line + "\n" + second},
	} {
		h.fail(http.MethodPost, "/v1/keys", orion, body, "INVALID_ARGUMENT", http.StatusBadRequest)
	}
}

func TestKeysPageByName(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	for _, name := range []string{"c", "a", "b"} {
		_, line := newKey(t, name)
		h.addKey(name, line)
	}

	var first api.KeyPage
	h.ok(http.MethodGet, "/v1/keys?limit=2", orion, nil, &first)
	if len(first.Items) != 2 || first.Items[0].Name != "a" || !first.HasMore || first.NextCursor == nil {
		t.Fatalf("first page = %+v", first)
	}
	var second api.KeyPage
	h.ok(http.MethodGet, "/v1/keys?limit=2&cursor="+*first.NextCursor, orion, nil, &second)
	if len(second.Items) != 1 || second.Items[0].Name != "c" || second.HasMore || second.NextCursor != nil {
		t.Fatalf("second page = %+v", second)
	}
}
