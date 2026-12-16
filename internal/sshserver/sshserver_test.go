package sshserver_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/sshserver"
	"github.com/markmals/hangar/internal/sshserver/sshservertest"
)

type outcome struct {
	stdout, stderr string
	exit           int
}

// ssh runs the system ssh client against the server, user hangar, feeding it
// stdin.
func ssh(t *testing.T, server *sshservertest.Running, id sshservertest.Identity, stdin string, args ...string) outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := sshservertest.Command(t, id)
	argv := append(append(append(command[1:], server.ClientOptions(t)...), "-l", "hangar"), args...)
	cmd := exec.CommandContext(ctx, command[0], argv...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("ssh %v: %v", args, err)
	}
	return outcome{stdout: stdout.String(), stderr: stderr.String(), exit: cmd.ProcessState.ExitCode()}
}

func start(t *testing.T, ids ...sshservertest.Identity) (*sshservertest.Running, *sshservertest.Keys) {
	t.Helper()
	sshservertest.RequireSSH(t)
	keys := sshservertest.NewKeys(ids...)
	return sshservertest.Start(t, keys, sshservertest.InfoHandler(1)), keys
}

const infoRequest = "GET /info HTTP/1.1\r\nHost: hangar\r\n\r\n"

func readInfo(t *testing.T, stdout string) api.ServiceInfo {
	t.Helper()
	resp, err := http.ReadResponse(bufio.NewReader(strings.NewReader(stdout)), nil)
	if err != nil {
		t.Fatalf("the session's output is no HTTP response: %v\n%s", err, stdout)
	}
	defer resp.Body.Close()
	var info api.ServiceInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatalf("GET /info body: %v", err)
	}
	return info
}

func TestAPISessionCarriesHTTPWithTheKeysNameAsTheActor(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := start(t, laptop)

	got := ssh(t, server, laptop, infoRequest, "127.0.0.1", "api")

	if got.exit != 0 {
		t.Fatalf("ssh api exited %d: %s", got.exit, got.stderr)
	}
	if info := readInfo(t, got.stdout); info.Version != "ssh-key/mark-mac" {
		t.Fatalf("the handler saw actor %q, want ssh-key/mark-mac", info.Version)
	}
}

func TestAPISessionServesSeveralRequestsOnOneConnection(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := start(t, laptop)

	got := ssh(t, server, laptop, infoRequest+infoRequest, "127.0.0.1", "api")

	if got.exit != 0 {
		t.Fatalf("ssh api exited %d: %s", got.exit, got.stderr)
	}
	if n := strings.Count(got.stdout, "HTTP/1.1 200 OK"); n != 2 {
		t.Fatalf("got %d responses, want 2:\n%s", n, got.stdout)
	}
}

func TestUnauthorizedKeyIsRefused(t *testing.T) {
	server, _ := start(t, sshservertest.NewIdentity(t, "mark-mac"))
	stranger := sshservertest.NewIdentity(t, "stranger")

	got := ssh(t, server, stranger, infoRequest, "127.0.0.1", "api")

	if got.exit != 255 || !strings.Contains(got.stderr, "Permission denied (publickey)") {
		t.Fatalf("ssh with an unauthorized key = exit %d, %q; want 255 and Permission denied (publickey)", got.exit, got.stderr)
	}
}

func TestRemovedKeyIsRefusedOnTheNextConnection(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, keys := start(t, laptop)
	if got := ssh(t, server, laptop, infoRequest, "127.0.0.1", "api"); got.exit != 0 {
		t.Fatalf("first connection exited %d: %s", got.exit, got.stderr)
	}

	keys.Remove(laptop)

	got := ssh(t, server, laptop, infoRequest, "127.0.0.1", "api")
	if got.exit != 255 || !strings.Contains(got.stderr, "Permission denied (publickey)") {
		t.Fatalf("ssh with a removed key = exit %d, %q; want 255 and Permission denied (publickey)", got.exit, got.stderr)
	}
}

func TestEverythingButTheAPICommandIsRefused(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := start(t, laptop)
	cases := map[string]struct {
		args    []string
		message string
	}{
		"shell":                     {args: []string{"-T", "127.0.0.1"}, message: "no shell"},
		"interactive shell":         {args: []string{"-tt", "127.0.0.1"}, message: "no shell"},
		"terminal for api":          {args: []string{"-tt", "127.0.0.1", "api"}, message: "no terminal"},
		"other command":             {args: []string{"127.0.0.1", "ls", "/"}, message: `unknown command "ls /"`},
		"api with arguments":        {args: []string{"127.0.0.1", "api", "--debug"}, message: `unknown command "api --debug"`},
		"subsystem":                 {args: []string{"-s", "127.0.0.1", "sftp"}, message: `no subsystem "sftp"`},
		"command starting with api": {args: []string{"127.0.0.1", "apis"}, message: `unknown command "apis"`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := ssh(t, server, laptop, "", c.args...)
			if got.exit != 1 {
				t.Errorf("exit = %d, want 1 (stderr %q)", got.exit, got.stderr)
			}
			if !strings.Contains(got.stderr, c.message) || !strings.Contains(got.stderr, "only the `api` command") {
				t.Errorf("stderr = %q, want it to say %q and name the `api` command", got.stderr, c.message)
			}
			if strings.Contains(got.stdout, "HTTP/1.1") {
				t.Errorf("a refused session answered HTTP: %q", got.stdout)
			}
		})
	}
}

func TestRemotePortForwardingIsRefused(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := start(t, laptop)

	got := ssh(t, server, laptop, "", "-N", "-o", "ExitOnForwardFailure=yes", "-R", "0:127.0.0.1:9", "127.0.0.1")

	if got.exit != 255 || !strings.Contains(got.stderr, "remote port forwarding failed") {
		t.Fatalf("ssh -R = exit %d, %q; want 255 and remote port forwarding failed", got.exit, got.stderr)
	}
}

func TestLocalForwardingIsRefused(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := start(t, laptop)
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	dir, err := os.MkdirTemp("", "hf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	cases := map[string]struct{ local, network, spec string }{
		"port":   {local: freePort(t), network: "tcp", spec: target.Addr().String()},
		"socket": {local: filepath.Join(dir, "f.sock"), network: "unix", spec: "/run/hangar/hangar.sock"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			stderr := forwardOnce(t, server, laptop, c.network, c.local, c.spec)
			if !strings.Contains(stderr, "administratively prohibited") || !strings.Contains(stderr, "only the `api` command") {
				t.Fatalf("ssh -L stderr = %q, want the forward refused naming the `api` command", stderr)
			}
		})
	}
}

// forwardOnce runs `ssh -N -L local:spec`, connects to the local end once and
// returns ssh's stderr after the connection closes.
func forwardOnce(t *testing.T, server *sshservertest.Running, id sshservertest.Identity, network, local, spec string) string {
	t.Helper()
	command := sshservertest.Command(t, id)
	argv := append(append(command[1:], server.ClientOptions(t)...), "-l", "hangar", "-N", "-L", local+":"+spec, "127.0.0.1")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command[0], argv...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()

	conn := dialEventually(t, ctx, network, local)
	if n, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatalf("the forward carried %d bytes; want it refused", n)
	}
	conn.Close()
	cmd.Process.Kill()
	cmd.Wait()
	return stderr.String()
}

func dialEventually(t *testing.T, ctx context.Context, network, address string) net.Conn {
	t.Helper()
	for {
		conn, err := net.Dial(network, address)
		if err == nil {
			return conn
		}
		select {
		case <-ctx.Done():
			t.Fatalf("ssh never listened on %s: %v", address, err)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestSessionsAreLoggedWithKeyRemoteAndCommand(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := start(t, laptop)

	ssh(t, server, laptop, infoRequest, "127.0.0.1", "api")
	ssh(t, server, laptop, "", "127.0.0.1", "ls")

	logs := server.Logs()
	for _, want := range []string{`"key":"mark-mac"`, `"remote":"127.0.0.1:`, `"command":"api"`, `"command":"ls"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %s:\n%s", want, logs)
		}
	}
}

func TestHostKeyIsGeneratedOnceReadableOnlyByTheService(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh_host_ed25519_key")
	config := sshserver.Config{
		Listen:      "127.0.0.1:0",
		HostKeyPath: path,
		Authorize:   sshservertest.NewKeys().Authorize,
		Handler:     http.NotFoundHandler(),
	}

	first, err := sshserver.New(config)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("no host key at %s: %v", path, err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("host key permissions = %#o, want 0600", info.Mode().Perm())
	}
	if got := first.HostKey().Type(); got != gossh.KeyAlgoED25519 {
		t.Errorf("host key type = %s, want ssh-ed25519", got)
	}

	second, err := sshserver.New(config)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.HostKey().Marshal(), second.HostKey().Marshal()) {
		t.Fatal("a second start generated another host key instead of loading the first")
	}
}

func TestUnreadableHostKeyFailsToStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh_host_ed25519_key")
	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := sshserver.New(sshserver.Config{
		HostKeyPath: path,
		Authorize:   sshservertest.NewKeys().Authorize,
		Handler:     http.NotFoundHandler(),
	})
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("New() with a garbage host key = %v, want an error naming %s", err, path)
	}
}

func TestServeReturnsWhenTheContextEnds(t *testing.T) {
	server, err := sshserver.New(sshserver.Config{
		HostKeyPath: filepath.Join(t.TempDir(), "key"),
		Authorize:   sshservertest.NewKeys().Authorize,
		Handler:     http.NotFoundHandler(),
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
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("Serve() = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after the context ended")
	}
	if _, err := net.Dial("tcp", listener.Addr().String()); err == nil {
		t.Fatal("the listener still accepts connections")
	}
}

// apiSession starts `ssh ... api` with its input and output open, for a test
// that talks HTTP through it while the server changes.
type apiSession struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *bufio.Reader
}

func openAPISession(t *testing.T, server *sshservertest.Running, id sshservertest.Identity) *apiSession {
	t.Helper()
	command := sshservertest.Command(t, id)
	argv := append(append(command[1:], server.ClientOptions(t)...), "-l", "hangar", "127.0.0.1", "api")
	cmd := exec.Command(command[0], argv...)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	return &apiSession{cmd: cmd, input: input, output: bufio.NewReader(output)}
}

func (s *apiSession) get(path string) (string, error) {
	if _, err := io.WriteString(s.input, "GET "+path+" HTTP/1.1\r\nHost: hangar\r\n\r\n"); err != nil {
		return "", err
	}
	resp, err := http.ReadResponse(s.output, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

func TestShutdownEndsAnIdleAPISessionAtOnce(t *testing.T) {
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	server, _ := start(t, laptop)
	session := openAPISession(t, server, laptop)
	if _, err := session.get("/info"); err != nil {
		t.Fatal(err)
	}

	begin := time.Now()
	if err := server.Stop(); err != nil {
		t.Fatal(err)
	}

	if elapsed := time.Since(begin); elapsed > 3*time.Second {
		t.Fatalf("shutdown took %v with an idle session open; it should not wait for it", elapsed)
	}
	if err := session.cmd.Wait(); err != nil {
		t.Fatalf("the idle session ended with %v, want a clean exit", err)
	}
}

func TestShutdownLetsAnInFlightRequestFinish(t *testing.T) {
	sshservertest.RequireSSH(t)
	laptop := sshservertest.NewIdentity(t, "mark-mac")
	started, release := make(chan struct{}), make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Write([]byte("finished"))
	})
	server := sshservertest.Start(t, sshservertest.NewKeys(laptop), handler)
	session := openAPISession(t, server, laptop)
	type result struct {
		body string
		err  error
	}
	responses := make(chan result, 1)
	go func() {
		body, err := session.get("/slow")
		responses <- result{body, err}
	}()
	<-started

	stopped := make(chan error, 1)
	go func() { stopped <- server.Stop() }()
	waitUntilRefused(t, net.JoinHostPort(server.Address, strconv.Itoa(server.Port)))
	close(release)

	if got := <-responses; got.err != nil || got.body != "finished" {
		t.Fatalf("in-flight request = %q, %v; want finished", got.body, got.err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
}

// waitUntilRefused waits for a stopping server to close its listener.
func waitUntilRefused(t *testing.T, address string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.Dial("tcp", address)
		if err != nil {
			return
		}
		conn.Close()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s still accepts connections", address)
}

func TestListenAndServeOnAnAddressInUseIsUnavailable(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	server, err := sshserver.New(sshserver.Config{
		Listen:      taken.Addr().String(),
		HostKeyPath: filepath.Join(t.TempDir(), "key"),
		Authorize:   sshservertest.NewKeys().Authorize,
		Handler:     http.NotFoundHandler(),
	})
	if err != nil {
		t.Fatal(err)
	}

	err = server.ListenAndServe(context.Background())
	if !failure.Is(err, failure.Unavailable) {
		t.Fatalf("ListenAndServe on a taken address = %v, want UNAVAILABLE", err)
	}
}
