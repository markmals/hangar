package transport

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
)

func localHTTPClient(h hosts.Host) *http.Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", h.Socket)
		if err != nil {
			return nil, socketFailure(h, err)
		}
		return conn, nil
	}
	return &http.Client{Transport: &http.Transport{DialContext: dial}}
}

func socketFailure(h hosts.Host, err error) *failure.Error {
	if errors.Is(err, fs.ErrPermission) {
		return failure.New(failure.PreconditionFailed, "this user may not open the service's socket %s", h.Socket).
			With("host", h.Name).
			With("reason", "socket-permission-denied").
			With("socket", h.Socket).
			Suggest("Join the socket's group (sudo usermod -aG hangar $USER), then log in again")
	}
	return failure.New(failure.Unavailable, "the local service does not answer on %s", h.Socket).
		With("host", h.Name).
		With("socket", h.Socket).
		With("error", err.Error())
}
