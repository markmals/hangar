package transport_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/listen"
	"github.com/markmals/hangar/internal/sshserver/sshservertest"
	"github.com/markmals/hangar/internal/transport"
)

func context10s(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// record stores the server as host "test" and returns the host and the ssh
// configuration that reaches it with the identity.
func record(t *testing.T, server *sshservertest.Running, hostKey string, id sshservertest.Identity) (hosts.Host, transport.SSH) {
	t.Helper()
	store := hosts.Store{Dir: t.TempDir()}
	h := hosts.Host{Name: "test", Kind: hosts.KindSSH, Address: server.Address, Port: server.Port, HostKey: hostKey}
	if err := store.Put(h); err != nil {
		t.Fatal(err)
	}
	return h, transport.SSH{Command: sshservertest.Command(t, id), KnownHostsFile: store.KnownHostsFile()}
}

func startServer(t *testing.T, apiVersion int, ids ...sshservertest.Identity) (*sshservertest.Running, *sshservertest.Keys) {
	t.Helper()
	sshservertest.RequireSSH(t)
	keys := sshservertest.NewKeys(ids...)
	return sshservertest.Start(t, keys, sshservertest.InfoHandler(apiVersion)), keys
}

func requireFailure(t *testing.T, err error, code failure.Code, reason string) *failure.Error {
	t.Helper()
	if !failure.Is(err, code) {
		t.Fatalf("error = %v, want %s", err, code)
	}
	failed := failure.As(err)
	if reason != "" && failed.Details["reason"] != reason {
		t.Fatalf("details.reason = %v, want %s (%+v)", failed.Details["reason"], reason, failed)
	}
	return failed
}

func TestClientReachesARecordedHostAsTheAuthorizedKey(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := startServer(t, 1, laptop)
	h, ssh := record(t, server, server.HostKey(), laptop)

	client, info, err := transport.Client(context10s(t), h, ssh)
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "ssh-key/mark-mac" || info.ApiVersion != 1 {
		t.Fatalf("info = %+v, want the service to see ssh-key/mark-mac", info)
	}

	resp, err := client.GetInfoWithResponse(context10s(t))
	if err != nil || resp.JSON200 == nil {
		t.Fatalf("a second call through the client = %v, %v", resp, err)
	}
}

func TestUnauthorizedKeyIsKeyNotAuthorizedWithItsFingerprint(t *testing.T) {
	server, _ := startServer(t, 1, sshservertest.NewIdentity(t, "mark-mac"))
	stranger := sshservertest.NewIdentity(t, "stranger")
	h, ssh := record(t, server, server.HostKey(), stranger)

	_, _, err := transport.Client(context10s(t), h, ssh)

	failed := requireFailure(t, err, failure.PreconditionFailed, "key-not-authorized")
	if failed.Details["host"] != "test" {
		t.Errorf("details.host = %v, want test", failed.Details["host"])
	}
	if keys, _ := failed.Details["keys"].([]string); !slices.Equal(keys, []string{stranger.Fingerprint()}) {
		t.Errorf("details.keys = %v, want [%s]", failed.Details["keys"], stranger.Fingerprint())
	}
	if !slices.Contains(failed.Suggestions, "On test: hangar keys add <name> --public-key - < key.pub") {
		t.Errorf("suggestions = %q, want the `hangar keys add` command to run on test", failed.Suggestions)
	}
}

func TestKeyNotAuthorizedListsTheAgentsKeysToo(t *testing.T) {
	if _, err := exec.LookPath("ssh-agent"); err != nil {
		t.Skip("skipping: ssh-agent is not installed")
	}
	server, _ := startServer(t, 1, sshservertest.NewIdentity(t, "mark-mac"))
	file, agentKey := sshservertest.NewIdentity(t, "file"), sshservertest.NewIdentity(t, "agent")
	socket := startAgent(t, agentKey)
	h, ssh := record(t, server, server.HostKey(), file)
	ssh.Command = sshservertest.CommandWithConfig(t, "IdentityFile "+file.PrivateKeyFile, "IdentityAgent "+socket)

	_, _, err := transport.Client(context10s(t), h, ssh)

	failed := requireFailure(t, err, failure.PreconditionFailed, "key-not-authorized")
	keys, _ := failed.Details["keys"].([]string)
	if !slices.Contains(keys, file.Fingerprint()) || !slices.Contains(keys, agentKey.Fingerprint()) {
		t.Fatalf("details.keys = %v, want the file's %s and the agent's %s", keys, file.Fingerprint(), agentKey.Fingerprint())
	}
}

// startAgent runs an ssh-agent holding the identity and returns its socket.
func startAgent(t *testing.T, id sshservertest.Identity) string {
	t.Helper()
	socket := shortSocketPath(t)
	agent := exec.Command("ssh-agent", "-D", "-a", socket)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agent.Process.Kill(); agent.Wait() })
	ctx := context10s(t)
	for {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("ssh-agent never listened")
		case <-time.After(10 * time.Millisecond):
		}
	}
	add := exec.CommandContext(ctx, "ssh-add", id.PrivateKeyFile)
	add.Env = append(os.Environ(), "SSH_AUTH_SOCK="+socket)
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("ssh-add: %v: %s", err, out)
	}
	return socket
}

func TestRemovedKeyIsRefusedOnTheNextConnection(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, keys := startServer(t, 1, laptop)
	h, ssh := record(t, server, server.HostKey(), laptop)
	if _, _, err := transport.Client(context10s(t), h, ssh); err != nil {
		t.Fatal(err)
	}

	keys.Remove(laptop)

	_, _, err := transport.Client(context10s(t), h, ssh)
	requireFailure(t, err, failure.PreconditionFailed, "key-not-authorized")
}

func TestChangedHostKeyNamesBothFingerprints(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	before, _ := startServer(t, 1, laptop)
	after, _ := startServer(t, 1, laptop)
	// The host was recorded with the first key; the service now presents another.
	h, ssh := record(t, after, before.HostKey(), laptop)

	_, _, err := transport.Client(context10s(t), h, ssh)

	failed := requireFailure(t, err, failure.PreconditionFailed, "host-key-changed")
	if want := gossh.FingerprintSHA256(before.Server.HostKey()); failed.Details["expected"] != want {
		t.Errorf("details.expected = %v, want %s", failed.Details["expected"], want)
	}
	if want := gossh.FingerprintSHA256(after.Server.HostKey()); failed.Details["presented"] != want {
		t.Errorf("details.presented = %v, want %s", failed.Details["presented"], want)
	}
}

func TestUnreachableHostIsUnavailableWithSSHsMessage(t *testing.T) {
	sshservertest.RequireSSH(t)
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	h := hosts.Host{Name: "test", Kind: hosts.KindSSH, Address: "127.0.0.1", Port: port, HostKey: laptop.AuthorizedKey()}

	_, _, err = transport.Client(context10s(t), h, transport.SSH{Command: sshservertest.Command(t, laptop), KnownHostsFile: os.DevNull})

	failed := requireFailure(t, err, failure.Unavailable, "")
	if !failed.Retryable || failed.Details["host"] != "test" {
		t.Errorf("failure = %+v, want retryable with details.host test", failed)
	}
	if message, _ := failed.Details["ssh"].(string); !strings.Contains(message, "Connection refused") {
		t.Errorf("details.ssh = %q, want ssh's own message", message)
	}
}

func TestAPIVersionMismatchSaysWhichSideToUpgrade(t *testing.T) {
	cases := map[string]struct {
		service int
		upgrade string
	}{
		"newer service": {service: 2, upgrade: "this machine"},
		"older service": {service: 0, upgrade: "on test"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			laptop := sshservertest.NewIdentity(t, "mark-mac")
			server, _ := startServer(t, c.service, laptop)
			h, ssh := record(t, server, server.HostKey(), laptop)

			_, _, err := transport.Client(context10s(t), h, ssh)

			failed := requireFailure(t, err, failure.PreconditionFailed, "api-version")
			if failed.Details["client"] != 1 || failed.Details["service"] != c.service {
				t.Errorf("details = %+v, want client 1 and service %d", failed.Details, c.service)
			}
			if len(failed.Suggestions) != 1 || !strings.Contains(failed.Suggestions[0], c.upgrade) {
				t.Errorf("suggestions = %q, want one to upgrade %s", failed.Suggestions, c.upgrade)
			}
		})
	}
}

func TestServiceFailurePassesThroughWithItsCode(t *testing.T) {
	sshservertest.RequireSSH(t)
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"error":{"code":"UNAVAILABLE","message":"starting up","retryable":true,"details":{"phase":"image"},"suggestions":["retry"]}}`))
	})
	server := sshservertest.Start(t, sshservertest.NewKeys(laptop), handler)
	h, ssh := record(t, server, server.HostKey(), laptop)

	_, _, err := transport.Client(context10s(t), h, ssh)

	failed := requireFailure(t, err, failure.Unavailable, "")
	if failed.Message != "starting up" || failed.Details["phase"] != "image" || !slices.Equal(failed.Suggestions, []string{"retry"}) {
		t.Fatalf("failure = %+v, want the service's own", failed)
	}
}

func TestClientGivesUpWhenTheContextEnds(t *testing.T) {
	sshservertest.RequireSSH(t)
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	server := sshservertest.Start(t, sshservertest.NewKeys(laptop), handler)
	h, ssh := record(t, server, server.HostKey(), laptop)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	_, _, err := transport.Client(ctx, h, ssh)

	if failed := requireFailure(t, err, failure.Timeout, ""); failed.Details["host"] != "test" {
		t.Fatalf("details.host = %v, want test", failed.Details["host"])
	}
}

func TestProbeHostReturnsThePresentedHostKeyAndInfo(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := startServer(t, 1, laptop)

	probe, err := transport.ProbeHost(context10s(t), "test", server.Address, server.Port,
		transport.SSH{Command: sshservertest.Command(t, laptop)})

	if err != nil {
		t.Fatal(err)
	}
	if probe.HostKey != server.HostKey() {
		t.Errorf("HostKey = %q, want %q", probe.HostKey, server.HostKey())
	}
	if probe.Info.Version != "ssh-key/mark-mac" {
		t.Errorf("Info.Version = %q, want ssh-key/mark-mac", probe.Info.Version)
	}
}

func TestProbeHostReportsAnUnauthorizedKey(t *testing.T) {
	server, _ := startServer(t, 1, sshservertest.NewIdentity(t, "mark-mac"))
	stranger := sshservertest.NewIdentity(t, "stranger")

	_, err := transport.ProbeHost(context10s(t), "test", server.Address, server.Port,
		transport.SSH{Command: sshservertest.Command(t, stranger)})

	requireFailure(t, err, failure.PreconditionFailed, "key-not-authorized")
}

func TestProbeHostChecksTheAPIVersion(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := startServer(t, 2, laptop)

	_, err := transport.ProbeHost(context10s(t), "test", server.Address, server.Port,
		transport.SSH{Command: sshservertest.Command(t, laptop)})

	requireFailure(t, err, failure.PreconditionFailed, "api-version")
}

func TestProbeHostRefusesAnAddressSSHWouldTakeForAnOption(t *testing.T) {
	_, err := transport.ProbeHost(context10s(t), "test", "-oProxyCommand=touch /tmp/pwned", 2222, transport.SSH{})
	requireFailure(t, err, failure.InvalidArgument, "")
}

func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ht")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "hangar.sock")
}

func TestClientReachesTheLocalSocketAsTheUnixUser(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	path := shortSocketPath(t)
	listener, err := listen.Socket(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- listen.Serve(ctx, listener, sshservertest.InfoHandler(1)) }()
	t.Cleanup(func() { cancel(); <-served })

	_, info, err := transport.Client(context10s(t), hosts.Host{Name: hosts.LocalName, Kind: hosts.KindLocal, Socket: path}, transport.SSH{})

	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "unix-user/"+me.Username {
		t.Fatalf("the service saw %q, want unix-user/%s", info.Version, me.Username)
	}
}

func TestLocalSocketNobodyAnswersOnIsUnavailable(t *testing.T) {
	path := shortSocketPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()

	_, _, err = transport.Client(context10s(t), hosts.Host{Name: hosts.LocalName, Kind: hosts.KindLocal, Socket: path}, transport.SSH{})

	if failed := requireFailure(t, err, failure.Unavailable, ""); failed.Details["socket"] != path {
		t.Fatalf("details.socket = %v, want %s", failed.Details["socket"], path)
	}
}

func TestLocalSocketTheUserMayNotOpenSaysHowToJoinItsGroup(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("skipping: root may open any socket")
	}
	path := shortSocketPath(t)
	listener, err := listen.Socket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}

	_, _, err = transport.Client(context10s(t), hosts.Host{Name: hosts.LocalName, Kind: hosts.KindLocal, Socket: path}, transport.SSH{})

	failed := requireFailure(t, err, failure.PreconditionFailed, "socket-permission-denied")
	if len(failed.Suggestions) == 0 || !strings.Contains(failed.Suggestions[0], "group") {
		t.Fatalf("suggestions = %q, want one to join the socket's group", failed.Suggestions)
	}
}

func TestResponseFailurePassesTheServicesErrorThrough(t *testing.T) {
	body := []byte(`{"error":{"code":"CONFLICT","message":"LINUX_RUNNER is set to macos","retryable":false,"details":{"variable":"LINUX_RUNNER","value":"macos"},"suggestions":[]}}`)

	failed := transport.ResponseFailure(http.StatusConflict, body)

	if failed.Code != failure.Conflict || failed.Message != "LINUX_RUNNER is set to macos" || failed.Details["value"] != "macos" {
		t.Fatalf("ResponseFailure() = %+v, want the service's CONFLICT", failed)
	}
}

func TestResponseFailureWithoutAnEnvelopeIsInternal(t *testing.T) {
	for _, body := range []string{"<html>bad gateway</html>", `{"error":{"code":"NOPE","message":"x"}}`, ""} {
		failed := transport.ResponseFailure(http.StatusBadGateway, []byte(body))
		if failed.Code != failure.Internal || failed.Details["status"] != http.StatusBadGateway {
			t.Errorf("ResponseFailure(502, %q) = %+v, want INTERNAL with details.status 502", body, failed)
		}
		if failed.Details == nil || failed.Suggestions == nil {
			t.Errorf("ResponseFailure(502, %q) has nil details or suggestions", body)
		}
	}
}
