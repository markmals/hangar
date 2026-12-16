// Package sshservertest runs the service's SSH server in tests, on a loopback
// port with a throwaway host key, and gives the system ssh client an identity
// and a configuration of its own, so neither the user's keys, agent nor
// ~/.ssh/config take part.
package sshservertest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/sshserver"
)

// RequireSSH skips the test when the system ssh client is not installed.
func RequireSSH(t testing.TB) {
	t.Helper()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("skipping: the ssh client is not installed (install openssh-client)")
	}
}

// Identity is a client key pair written to a temporary directory.
type Identity struct {
	// Name is the name a server authorizes the key under.
	Name           string
	PrivateKeyFile string
	PublicKey      gossh.PublicKey
}

// Fingerprint is the key's SHA256 fingerprint.
func (id Identity) Fingerprint() string { return gossh.FingerprintSHA256(id.PublicKey) }

// AuthorizedKey is the public key in authorized_keys format.
func (id Identity) AuthorizedKey() string {
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(id.PublicKey)))
}

// NewIdentity generates an ed25519 key pair, writing the private key (0600)
// and its .pub file.
func NewIdentity(t testing.TB, name string) Identity {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := gossh.MarshalPrivateKey(private, name)
	if err != nil {
		t.Fatal(err)
	}
	key, err := gossh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".pub", gossh.MarshalAuthorizedKey(key), 0o644); err != nil {
		t.Fatal(err)
	}
	return Identity{Name: name, PrivateKeyFile: path, PublicKey: key}
}

// Command is the ssh command line a test runs ssh with: a configuration that
// offers only the identity, with no agent, and keeps ssh from reading the
// user's configuration or known hosts.
func Command(t testing.TB, id Identity) []string {
	t.Helper()
	return CommandWithConfig(t, "IdentityFile "+id.PrivateKeyFile, "IdentitiesOnly yes", "IdentityAgent none")
}

// CommandWithConfig is Command with the identity lines of the configuration
// given, such as "IdentityAgent /path/to/agent.sock".
func CommandWithConfig(t testing.TB, identity ...string) []string {
	t.Helper()
	lines := append([]string{"Host *"}, identity...)
	lines = append(lines,
		"PreferredAuthentications publickey",
		"UserKnownHostsFile /dev/null",
		"GlobalKnownHostsFile /dev/null",
		"ControlMaster no",
		"ControlPath none",
		"ConnectTimeout 10",
		"",
	)
	path := filepath.Join(t.TempDir(), "ssh_config")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n  ")), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"ssh", "-F", path}
}

// Keys is an Authorizer over a set of identities that tests change while a
// server runs.
type Keys struct {
	mu    sync.Mutex
	names map[string]string
}

// NewKeys authorizes the identities.
func NewKeys(ids ...Identity) *Keys {
	k := &Keys{names: map[string]string{}}
	for _, id := range ids {
		k.Add(id)
	}
	return k
}

// Add authorizes the identity under its name.
func (k *Keys) Add(id Identity) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.names[string(id.PublicKey.Marshal())] = id.Name
}

// Remove stops authorizing the identity.
func (k *Keys) Remove(id Identity) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.names, string(id.PublicKey.Marshal()))
}

// Authorize is the sshserver.Authorizer.
func (k *Keys) Authorize(_ context.Context, key gossh.PublicKey) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	name, ok := k.names[string(key.Marshal())]
	return name, ok
}

// Running is a server listening on a loopback port until the test ends.
type Running struct {
	Server      *sshserver.Server
	Address     string
	Port        int
	HostKeyPath string
	logs        *lockedBuffer
	stop        func() error
}

// Stop ends the server's context and returns what Serve returned.
func (r *Running) Stop() error { return r.stop() }

// HostKey is the server's host key in authorized_keys format.
func (r *Running) HostKey() string {
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(r.Server.HostKey())))
}

// Logs is everything the server logged so far, as JSON lines.
func (r *Running) Logs() string { return r.logs.String() }

// ClientOptions is the ssh options that reach the server's port in batch
// mode and connect only if it presents its host key.
func (r *Running) ClientOptions(t testing.TB) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte("hangar-test "+r.HostKey()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{
		"-p", fmt.Sprint(r.Port),
		"-o", "UserKnownHostsFile=" + path,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "HostKeyAlias=hangar-test",
		"-o", "BatchMode=yes",
	}
}

// Start runs a server with a fresh host key on 127.0.0.1 and an ephemeral
// port, stopping it when the test ends.
func Start(t testing.TB, keys *Keys, handler http.Handler) *Running {
	t.Helper()
	logs := &lockedBuffer{}
	hostKeyPath := filepath.Join(t.TempDir(), "ssh_host_ed25519_key")
	server, err := sshserver.New(sshserver.Config{
		Listen:      "127.0.0.1:0",
		HostKeyPath: hostKeyPath,
		Authorize:   keys.Authorize,
		Handler:     handler,
		Logger:      slog.New(slog.NewJSONHandler(logs, nil)),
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
	stop := sync.OnceValue(func() error {
		cancel()
		return <-served
	})
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("Serve() = %v", err)
		}
	})
	return &Running{
		Server:      server,
		Address:     "127.0.0.1",
		Port:        listener.Addr().(*net.TCPAddr).Port,
		HostKeyPath: hostKeyPath,
		logs:        logs,
		stop:        stop,
	}
}

// InfoHandler answers GET /info with the API version, reporting the request's
// actor as the service version ("ssh-key/<name>" or "unix-user/<name>") so a
// test can see who the service thought called. Every other path is NOT_FOUND.
func InfoHandler(apiVersion int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /info", func(w http.ResponseWriter, r *http.Request) {
		who := "no actor"
		if a, ok := actor.From(r.Context()); ok {
			who = fmt.Sprintf("%s/%s", a.Type, a.Name)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(api.ServiceInfo{Version: who, ApiVersion: apiVersion})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"error":{"code":"NOT_FOUND","message":"no route %s","retryable":false,"details":{"path":%q},"suggestions":[]}}`, r.URL.Path, r.URL.Path)
	})
	return mux
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
