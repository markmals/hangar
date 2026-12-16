package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

var (
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	repoPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	namePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// requireActor returns who made the request. Every listener records one, so
// a request without one is a bug in the service's wiring.
func requireActor(ctx context.Context) (actor.Actor, error) {
	who, ok := actor.From(ctx)
	if !ok {
		return actor.Actor{}, failure.New(failure.Internal, "the request did not come through a hangar listener")
	}
	return who, nil
}

// localActor returns who made a request that only the local socket may make,
// so a key can never authorize another.
func localActor(ctx context.Context) (actor.Actor, error) {
	who, err := requireActor(ctx)
	if err != nil {
		return who, err
	}
	if who.OverSSH() {
		return who, failure.New(failure.PreconditionFailed, "keys can be managed only on the host itself, through the local socket").
			With("reason", "local-socket-only").
			Suggest("On the host: hangar keys add <name> --public-key - < key.pub")
	}
	return who, nil
}

func apiActor(who actor.Actor) api.Actor {
	return api.Actor{Type: api.ActorType(who.Type), Name: who.Name}
}

// repositoryName validates owner and repo from a path and joins them.
func repositoryName(owner, repo string) (string, error) {
	full := owner + "/" + repo
	if !ownerPattern.MatchString(owner) || !repoPattern.MatchString(repo) {
		return "", failure.New(failure.InvalidArgument, "%q is not a repository such as markmals/ref", full).
			With("repository", full)
	}
	return full, nil
}

func splitRepository(full string) (owner, name string) {
	owner, name, _ = strings.Cut(full, "/")
	return owner, name
}

// withRepository names the repository in a failure from GitHub.
func withRepository(err error, full string) error {
	return failure.As(err).With("repository", full)
}

func validName(name string) error {
	if !namePattern.MatchString(name) {
		return failure.New(failure.InvalidArgument, "%q is not a name of lowercase letters, digits and hyphens", name).
			With("name", name)
	}
	return nil
}

func pageLimit(limit *int) (int, error) {
	if limit == nil {
		return defaultPageLimit, nil
	}
	if *limit < 1 || *limit > maxPageLimit {
		return 0, failure.New(failure.InvalidArgument, "limit %d is not between 1 and %d", *limit, maxPageLimit).
			With("parameter", "limit").With("minimum", 1).With("maximum", maxPageLimit)
	}
	return *limit, nil
}

func isSet(flag *bool) bool { return flag != nil && *flag }

// Cursors are opaque to clients: base64url-encoded JSON of a position.

func encodeCursor(position any) *string {
	encoded, err := json.Marshal(position)
	if err != nil {
		panic(err) // positions are plain structs
	}
	text := base64.RawURLEncoding.EncodeToString(encoded)
	return &text
}

// decodeCursor fills position from cursor and reports whether there was one.
func decodeCursor(cursor *string, position any) (bool, error) {
	if cursor == nil {
		return false, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(*cursor)
	if err == nil {
		err = json.Unmarshal(decoded, position)
	}
	if err != nil {
		return false, failure.New(failure.InvalidArgument, "the cursor is not one this service returned").
			With("parameter", "cursor").Suggest("Repeat the request without --cursor to start from the first page")
	}
	return true, nil
}

// afterCursor is a position in a list sorted by a unique name.
type afterCursor struct {
	After string `json:"after"`
}
