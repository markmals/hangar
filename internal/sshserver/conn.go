package sshserver

import (
	"io"
	"net"
	"sync"

	"charm.land/ssh"
)

// sessionConn is an SSH session as a net.Conn for net/http. Reads come
// through an in-memory pipe, because the HTTP server needs read deadlines the
// session does not have; writes go straight to the session, so the client
// closing its input still lets the last response out.
type sessionConn struct {
	net.Conn
	sess   ssh.Session
	once   sync.Once
	closed chan struct{}
}

func newSessionConn(sess ssh.Session) *sessionConn {
	reader, input := net.Pipe()
	go func() {
		io.Copy(input, sess)
		input.Close()
	}()
	return &sessionConn{Conn: reader, sess: sess, closed: make(chan struct{})}
}

func (c *sessionConn) Write(p []byte) (int, error) { return c.sess.Write(p) }

// Close ends the session's output; the session handler then sends the exit
// status and closes the channel.
func (c *sessionConn) Close() error {
	c.once.Do(func() {
		c.sess.CloseWrite()
		c.Conn.Close()
		close(c.closed)
	})
	return nil
}

func (c *sessionConn) LocalAddr() net.Addr  { return c.sess.LocalAddr() }
func (c *sessionConn) RemoteAddr() net.Addr { return c.sess.RemoteAddr() }

// connListener hands net/http its one connection, then blocks until that
// connection or the listener closes, so http.Server.Serve returns when the
// session is done and http.Server.Shutdown does not wait for it.
type connListener struct {
	conn      *sessionConn
	accepted  chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func newConnListener(conn *sessionConn) *connListener {
	l := &connListener{conn: conn, accepted: make(chan struct{}, 1), done: make(chan struct{})}
	l.accepted <- struct{}{}
	return l
}

func (l *connListener) Accept() (net.Conn, error) {
	select {
	case <-l.accepted:
		return l.conn, nil
	case <-l.conn.closed:
		return nil, net.ErrClosed
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *connListener) Close() error {
	l.closeOnce.Do(func() { close(l.done) })
	return nil
}

func (l *connListener) Addr() net.Addr { return l.conn.LocalAddr() }
