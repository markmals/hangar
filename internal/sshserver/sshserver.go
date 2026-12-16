// Package sshserver is the service's SSH server, built with Wish. It speaks
// hangar's API and nothing else: it accepts public-key authentication only,
// against the authorized keys, and exactly one command, `api`, whose session
// becomes one HTTP/1.1 connection served by the same handler as the local
// socket. Shells, terminals, other commands, subsystems, and port or socket
// forwarding are refused.
package sshserver

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"charm.land/ssh"
	"charm.land/wish/v2"
	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/failure"
)

const (
	// handshakeTimeout drops a connection that has not authenticated in time,
	// so idle unauthenticated connections cannot pile up.
	handshakeTimeout = 30 * time.Second
	// shutdownGrace lets in-flight API sessions finish once the context ends.
	shutdownGrace = 10 * time.Second
)

// Authorizer names the authorized key, or reports that it is not authorized.
// It is consulted on every connection, so a removed key is refused at once.
type Authorizer func(ctx context.Context, key gossh.PublicKey) (name string, ok bool)

// Config configures the server.
type Config struct {
	// Listen is the address to listen on, such as ":2222".
	Listen string
	// HostKeyPath holds the server's ed25519 host key; it is generated on
	// first start, readable only by the service (0600).
	HostKeyPath string
	Authorize   Authorizer
	// Handler serves the API. Each request's context carries an
	// actor.SSHKey with the authorized key's name.
	Handler http.Handler
	Logger  *slog.Logger
}

// Server is a running SSH server.
type Server struct {
	cfg    Config
	signer gossh.Signer
	ssh    *ssh.Server

	mu       sync.Mutex
	sessions map[*http.Server]struct{}
}

// New loads or generates the host key and prepares the server.
func New(cfg Config) (*Server, error) {
	if cfg.Authorize == nil || cfg.Handler == nil {
		return nil, errors.New("sshserver: Config needs Authorize and Handler")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	signer, err := loadOrGenerateHostKey(cfg.HostKeyPath)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, signer: signer, sessions: map[*http.Server]struct{}{}}
	s.ssh, err = wish.NewServer(
		wish.WithAddress(cfg.Listen),
		func(srv *ssh.Server) error {
			srv.AddHostKey(signer)
			return nil
		},
		wish.WithPublicKeyAuth(s.authorize),
		wish.WithMiddleware(func(ssh.Handler) ssh.Handler { return s.handleSession }),
	)
	if err != nil {
		return nil, err
	}
	s.ssh.HandshakeTimeout = handshakeTimeout
	s.ssh.ChannelHandlers = map[string]ssh.ChannelHandler{
		"session":                        ssh.DefaultSessionHandler,
		"direct-tcpip":                   s.refuseChannel("port forwarding"),
		"direct-streamlocal@openssh.com": s.refuseChannel("socket forwarding"),
	}
	s.ssh.RequestHandlers = map[string]ssh.RequestHandler{
		"tcpip-forward":                   s.refuseRequest("remote port forwarding"),
		"streamlocal-forward@openssh.com": s.refuseRequest("remote socket forwarding"),
	}
	s.ssh.SubsystemHandlers = map[string]ssh.SubsystemHandler{"default": s.refuseSubsystem}
	return s, nil
}

// HostKey is the server's public host key.
func (s *Server) HostKey() gossh.PublicKey { return s.signer.PublicKey() }

// Serve accepts connections on listener until ctx ends.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	served := make(chan error, 1)
	go func() { served <- s.ssh.Serve(listener) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	// Closing the listener here, not only in Shutdown, also stops a Serve
	// that had not started accepting when ctx ended.
	listener.Close()
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	s.shutdownSessions(shutdown)
	if err := s.ssh.Shutdown(shutdown); err != nil {
		s.ssh.Close()
	}
	<-served
	return nil
}

// ListenAndServe listens on Config.Listen and serves until ctx ends.
func (s *Server) ListenAndServe(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return failure.New(failure.Unavailable, "cannot listen for SSH on %s: %v", s.cfg.Listen, err).
			With("address", s.cfg.Listen)
	}
	return s.Serve(ctx, listener)
}

// keyNameExtension carries the authorized key's name from authentication to
// the session in the connection's permissions. The SSH library keeps one set
// of permissions per offered key, so a connection gets the name of the key
// that actually authenticated it.
const keyNameExtension = "hangar-key-name"

func (s *Server) authorize(ctx ssh.Context, key ssh.PublicKey) bool {
	name, ok := s.cfg.Authorize(ctx, key)
	if !ok {
		s.cfg.Logger.Info("ssh key refused", "remote", ctx.RemoteAddr().String(), "fingerprint", gossh.FingerprintSHA256(key))
		return false
	}
	permissions := ctx.Permissions()
	if permissions.Extensions == nil {
		permissions.Extensions = map[string]string{}
	}
	permissions.Extensions[keyNameExtension] = name
	return true
}
