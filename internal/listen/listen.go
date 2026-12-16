// Package listen serves the service API on the local Unix socket, recording
// each connection's Unix user as the request's actor.
package listen

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/failure"
)

// shutdownGrace bounds how long in-flight requests may finish once the
// context ends; the service's own stop grace covers runners, not requests.
const shutdownGrace = 10 * time.Second

// Socket listens on a Unix socket at path, replacing a stale socket file, and
// makes it readable and writable by its owner and group only (0660), so only
// the service's group can open it.
func Socket(path string) (net.Listener, error) {
	if err := removeStale(path); err != nil {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, failure.New(failure.Unavailable, "cannot listen on %s: %v", path, err).With("socket", path)
	}
	if err := os.Chmod(path, 0o660); err != nil {
		listener.Close()
		return nil, failure.New(failure.Internal, "cannot restrict %s to its group: %v", path, err).With("socket", path)
	}
	return listener, nil
}

// removeStale removes a socket file nothing listens on, the trace of a
// service that stopped without cleaning up. It never removes another kind of
// file, nor a socket a running service still answers on.
func removeStale(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return failure.New(failure.PreconditionFailed, "cannot inspect %s: %v", path, err).With("socket", path)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return failure.New(failure.PreconditionFailed, "%s exists and is not a socket", path).
			With("socket", path).
			Suggest("Move " + path + " away or configure another service.socket")
	}
	if conn, err := net.Dial("unix", path); err == nil {
		conn.Close()
		return failure.New(failure.Unavailable, "another hangar service listens on %s", path).With("socket", path)
	}
	if err := os.Remove(path); err != nil {
		return failure.New(failure.PreconditionFailed, "cannot remove the stale socket %s: %v", path, err).With("socket", path)
	}
	return nil
}

// Serve serves handler on the listener until ctx ends, then shuts down
// gracefully. Each request's context carries an actor.UnixUser for the peer's
// user, read from the socket's peer credentials.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return actor.With(ctx, conn.(*peerConn).actor)
		},
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(&peerListener{Listener: listener}) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		server.Close()
	}
	<-served
	return nil
}
