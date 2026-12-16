package sshserver

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"charm.land/ssh"
	"charm.land/wish/v2"
	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/actor"
)

const onlyAPI = "this server runs only the `api` command"

func (s *Server) handleSession(sess ssh.Session) {
	_, _, terminal := sess.Pty()
	keyName := sess.Permissions().Extensions[keyNameExtension]
	logger := s.cfg.Logger.With("key", keyName, "remote", sess.RemoteAddr().String(), "command", sess.RawCommand())
	if reason := refusal(sess.RawCommand(), terminal); reason != "" {
		logger.Warn("ssh session refused", "terminal", terminal)
		wish.Fatalln(sess, reason)
		return
	}
	logger.Info("ssh session")
	s.serveAPI(sess, keyName)
}

// refusal says why a session cannot run, or "" for exactly `api` without a
// terminal: the only session this server serves.
func refusal(command string, terminal bool) string {
	command = strings.TrimSpace(command)
	switch {
	case command == "":
		return "hangar: this server has no shell; " + onlyAPI + ", which hangar starts for you"
	case command != "api":
		return fmt.Sprintf("hangar: unknown command %q; %s", command, onlyAPI)
	case terminal:
		return "hangar: this server allocates no terminal; " + onlyAPI + ", without one (ssh -T)"
	}
	return ""
}

// serveAPI serves the session's input and output as one HTTP/1.1 connection
// until either side closes it or the server shuts the session down.
func (s *Server) serveAPI(sess ssh.Session, keyName string) {
	conn := newSessionConn(sess)
	server := &http.Server{
		Handler:           s.cfg.Handler,
		ReadHeaderTimeout: 30 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.cfg.Logger.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return sess.Context() },
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context {
			return actor.With(ctx, actor.Actor{Type: actor.SSHKey, Name: keyName})
		},
	}
	s.track(server, true)
	defer s.track(server, false)
	server.Serve(newConnListener(conn))
	// Serve returns early when Shutdown closes the listener; the connection
	// may still be finishing a request.
	select {
	case <-conn.closed:
	case <-sess.Context().Done():
	}
}

func (s *Server) track(session *http.Server, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		s.sessions[session] = struct{}{}
	} else {
		delete(s.sessions, session)
	}
}

// shutdownSessions closes every idle API session at once and every busy one
// once its request finishes, so a client's idle keep-alive session does not
// hold the server open for the whole grace period.
func (s *Server) shutdownSessions(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for session := range s.sessions {
		go session.Shutdown(ctx)
	}
}

func (s *Server) refuseSubsystem(sess ssh.Session) {
	s.cfg.Logger.Warn("ssh subsystem refused",
		"key", sess.Permissions().Extensions[keyNameExtension],
		"remote", sess.RemoteAddr().String(),
		"subsystem", sess.Subsystem())
	wish.Fatalln(sess, fmt.Sprintf("hangar: no subsystem %q; %s", sess.Subsystem(), onlyAPI))
}

func (s *Server) refuseChannel(what string) ssh.ChannelHandler {
	return func(_ *ssh.Server, conn *gossh.ServerConn, channel gossh.NewChannel, _ ssh.Context) {
		s.cfg.Logger.Warn("ssh "+what+" refused",
			"key", conn.Permissions.Extensions[keyNameExtension],
			"remote", conn.RemoteAddr().String())
		channel.Reject(gossh.Prohibited, "hangar refuses "+what+"; "+onlyAPI)
	}
}

func (s *Server) refuseRequest(what string) ssh.RequestHandler {
	return func(ctx ssh.Context, _ *ssh.Server, _ *gossh.Request) (bool, []byte) {
		s.cfg.Logger.Warn("ssh "+what+" refused",
			"key", ctx.Permissions().Extensions[keyNameExtension],
			"remote", ctx.RemoteAddr().String())
		return false, nil
	}
}
