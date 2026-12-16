package listen

import (
	"fmt"
	"net"
	"os/user"
	"strconv"

	"github.com/markmals/hangar/internal/actor"
)

// peerListener accepts only connections whose peer credentials it can read,
// so every request has an actor; a connection without one is closed.
type peerListener struct {
	net.Listener
}

type peerConn struct {
	net.Conn
	actor actor.Actor
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		a, err := peerActor(conn)
		if err != nil {
			conn.Close()
			continue
		}
		return &peerConn{Conn: conn, actor: a}, nil
	}
}

func peerActor(conn net.Conn) (actor.Actor, error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return actor.Actor{}, fmt.Errorf("%T is not a Unix socket connection", conn)
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return actor.Actor{}, err
	}
	var uid uint32
	var credErr error
	if err := raw.Control(func(fd uintptr) { uid, credErr = peerUID(int(fd)) }); err != nil {
		return actor.Actor{}, err
	}
	if credErr != nil {
		return actor.Actor{}, credErr
	}
	return actor.Actor{Type: actor.UnixUser, Name: username(uid)}, nil
}

// username names the uid, or gives the number itself for a uid the user
// database does not know, as ls does.
func username(uid uint32) string {
	id := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(id); err == nil {
		return u.Username
	}
	return id
}
