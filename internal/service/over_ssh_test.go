package service

import (
	"context"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/sshserver"
	"github.com/markmals/hangar/internal/sshserver/sshservertest"
	"github.com/markmals/hangar/internal/transport"
)

// The service behind its real SSH server, driven by the system ssh client
// through the command's transport, as another machine reaches it.
func TestOverSSHChangesNameTheKeyAndKeysAreRefused(t *testing.T) {
	sshservertest.RequireSSH(t)
	h := newTestHarness(t)
	h.start()
	mac := sshservertest.NewIdentity(t, "mark-mac")
	orion := actor.Actor{Type: actor.UnixUser, Name: "orion"}
	h.ok("POST", "/v1/keys", orion, api.KeyAdd{Name: "mark-mac", PublicKey: mac.AuthorizedKey()}, nil)

	client := dialOverSSH(t, h, mac)
	ctx := context.Background()

	enabled, err := client.EnableRepoWithResponse(ctx, "markmals", "ref", &api.EnableRepoParams{})
	if err != nil || enabled.JSON200 == nil {
		t.Fatalf("enable over SSH = %v %s", err, enabled.Body)
	}
	if want := (api.Actor{Type: api.SshKey, Name: "mark-mac"}); enabled.JSON200.Actor != want {
		t.Fatalf("receipt actor = %+v, want %+v", enabled.JSON200.Actor, want)
	}
	changes, err := h.store.Changes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var recorded bool
	for _, change := range changes {
		if change.Target == "markmals/ref" {
			recorded = true
			if change.Actor != (actor.Actor{Type: actor.SSHKey, Name: "mark-mac"}) {
				t.Fatalf("change %+v does not name the key", change)
			}
		}
	}
	if !recorded {
		t.Fatal("the enrollment recorded no change")
	}

	other := sshservertest.NewIdentity(t, "other")
	added, err := client.AddKeyWithResponse(ctx, &api.AddKeyParams{}, api.KeyAdd{Name: "other", PublicKey: other.AuthorizedKey()})
	if err != nil {
		t.Fatal(err)
	}
	refused := transport.ResponseFailure(added.StatusCode(), added.Body)
	if refused.Code != "PRECONDITION_FAILED" || refused.Details["reason"] != "local-socket-only" {
		t.Fatalf("keys add over SSH = %d %s", added.StatusCode(), added.Body)
	}
	listed, err := client.ListKeysWithResponse(ctx, &api.ListKeysParams{})
	if err != nil {
		t.Fatal(err)
	}
	if listed.StatusCode() != 412 {
		t.Fatalf("keys list over SSH = %d %s", listed.StatusCode(), listed.Body)
	}
}

func dialOverSSH(t *testing.T, h *harness, id sshservertest.Identity) *api.ClientWithResponses {
	t.Helper()
	server, err := sshserver.New(sshserver.Config{
		Listen:      "127.0.0.1:0",
		HostKeyPath: filepath.Join(t.TempDir(), "ssh_host_ed25519_key"),
		Authorize:   h.svc.Authorize,
		Handler:     h.handler,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		<-served
	})

	host := hosts.Host{
		Name:    "tangerine",
		Kind:    hosts.KindSSH,
		Address: "127.0.0.1",
		Port:    listener.Addr().(*net.TCPAddr).Port,
		HostKey: strings.TrimSpace(string(gossh.MarshalAuthorizedKey(server.HostKey()))),
	}
	store := hosts.Store{Dir: t.TempDir()}
	if err := store.Put(host); err != nil {
		t.Fatal(err)
	}
	client, _, err := transport.Client(context.Background(), host, transport.SSH{
		Command:        sshservertest.Command(t, id),
		KnownHostsFile: store.KnownHostsFile(),
	})
	if err != nil {
		t.Fatalf("transport.Client: %v", err)
	}
	return client
}
