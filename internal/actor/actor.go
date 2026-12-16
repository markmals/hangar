// Package actor carries who made a request from the listener that accepted it
// to the code that records the change.
package actor

import "context"

// Type says how the caller was authenticated.
type Type string

const (
	// SSHKey is a caller that reached the service's SSH server with an
	// authorized key; Name is the key's name.
	SSHKey Type = "ssh-key"
	// UnixUser is a caller on the local socket; Name is its Unix user.
	UnixUser Type = "unix-user"
)

// Actor is who made a request.
type Actor struct {
	Type Type
	Name string
}

// OverSSH reports whether the request arrived through the SSH server.
func (a Actor) OverSSH() bool { return a.Type == SSHKey }

type contextKey struct{}

// With returns a context carrying the actor.
func With(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, contextKey{}, a)
}

// From returns the actor the listener recorded. A request without one did not
// come through a hangar listener.
func From(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(contextKey{}).(Actor)
	return a, ok
}
