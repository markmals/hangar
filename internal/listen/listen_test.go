package listen_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/listen"
)

// socketPath is short because macOS limits a socket path to 104 bytes.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "hangar.sock")
}

func TestSocketIsReadableAndWritableByOwnerAndGroupOnly(t *testing.T) {
	path := socketPath(t)
	listener, err := listen.Socket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("%s is %v, not a socket", path, info.Mode())
	}
	if got := info.Mode().Perm(); got != 0o660 {
		t.Fatalf("socket permissions = %#o, want 0660", got)
	}
}

func TestSocketReplacesAStaleSocketFile(t *testing.T) {
	path := socketPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()

	listener, err := listen.Socket(path)
	if err != nil {
		t.Fatalf("Socket over a stale socket file: %v", err)
	}
	listener.Close()
}

func TestSocketRefusesASocketAnotherServiceListensOn(t *testing.T) {
	path := socketPath(t)
	live, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	_, err = listen.Socket(path)
	if !failure.Is(err, failure.Unavailable) {
		t.Fatalf("Socket over a live socket = %v, want UNAVAILABLE", err)
	}
	if conn, dialErr := net.Dial("unix", path); dialErr != nil {
		t.Fatalf("the live socket stopped answering: %v", dialErr)
	} else {
		conn.Close()
	}
}

func TestSocketKeepsAFileThatIsNotASocket(t *testing.T) {
	path := socketPath(t)
	if err := os.WriteFile(path, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := listen.Socket(path)
	if !failure.Is(err, failure.PreconditionFailed) {
		t.Fatalf("Socket over a regular file = %v, want PRECONDITION_FAILED", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "keep me" {
		t.Fatalf("the regular file was replaced")
	}
}

func echoActor(w http.ResponseWriter, r *http.Request) {
	a, ok := actor.From(r.Context())
	if !ok {
		http.Error(w, "no actor", http.StatusInternalServerError)
		return
	}
	io.WriteString(w, string(a.Type)+"/"+a.Name)
}

func socketClient(path string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
}

func get(t *testing.T, client *http.Client) (int, string) {
	t.Helper()
	resp, err := client.Get("http://hangar/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func serve(t *testing.T, ctx context.Context, path string, handler http.Handler) <-chan error {
	t.Helper()
	listener, err := listen.Socket(path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- listen.Serve(ctx, listener, handler) }()
	return done
}

func TestServeRecordsThePeersUnixUserAsTheActor(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	path := socketPath(t)
	done := serve(t, ctx, path, http.HandlerFunc(echoActor))
	defer func() { cancel(); <-done }()

	status, body := get(t, socketClient(path))
	if status != http.StatusOK || body != "unix-user/"+me.Username {
		t.Fatalf("GET = %d %q, want 200 %q", status, body, "unix-user/"+me.Username)
	}
}

func TestServeFinishesInFlightRequestsWhenTheContextEnds(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		io.WriteString(w, "finished")
	})
	ctx, cancel := context.WithCancel(context.Background())
	path := socketPath(t)
	done := serve(t, ctx, path, handler)

	type result struct {
		body string
		err  error
	}
	responses := make(chan result, 1)
	go func() {
		resp, err := socketClient(path).Get("http://hangar/")
		if err != nil {
			responses <- result{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		responses <- result{string(body), err}
	}()
	<-started
	cancel()
	close(release)

	if got := <-responses; got.err != nil || got.body != "finished" {
		t.Fatalf("in-flight request = %q, %v; want finished", got.body, got.err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve() = %v, want nil after the context ended", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after the context ended")
	}
	if _, err := net.Dial("unix", path); err == nil {
		t.Fatal("the socket still accepts connections after Serve returned")
	}
}
