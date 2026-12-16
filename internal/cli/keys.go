package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/registry"
)

// localService is this machine's service, the only way to reach the keys: a
// key can never authorize another over SSH.
func (a *app) localService(in registry.Invocation) (hosts.Host, error) {
	socket := a.socket()
	if _, err := os.Stat(socket); errors.Is(err, fs.ErrNotExist) {
		return hosts.Host{}, failure.New(failure.PreconditionFailed, "this machine runs no hangar service: %s does not exist", socket).
			With("reason", "no-local-service").With("socket", socket).
			Suggest("ssh <host> " + in.Command.Usage())
	}
	return hosts.Host{Name: hosts.LocalName, Kind: hosts.KindLocal, Socket: socket}, nil
}

func (a *app) onLocalService(ctx context.Context, in registry.Invocation, op call) (json.RawMessage, error) {
	h, err := a.localService(in)
	if err != nil {
		return nil, err
	}
	return a.callHost(ctx, h, op)
}

func keysAdd(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	h, err := a.localService(in)
	if err != nil {
		return nil, err
	}
	key, err := a.readPublicKey(in.String("public-key"))
	if err != nil {
		return nil, err
	}
	dryRun := in.Bool("dry-run")
	return a.callHost(ctx, h, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.AddKeyWithResponse(ctx, &api.AddKeyParams{DryRun: &dryRun}, api.KeyAdd{Name: in.Arg("name"), PublicKey: key})
	})
}

// readPublicKey reads the key file, or standard input for "-".
func (a *app) readPublicKey(source string) (string, error) {
	var raw []byte
	var err error
	if source == "-" {
		raw, err = io.ReadAll(a.env.Stdin)
	} else {
		raw, err = os.ReadFile(source)
	}
	if err != nil {
		return "", failure.New(failure.InvalidArgument, "cannot read the public key from %s: %v", source, err).
			With("flag", "public-key").Suggest("hangar schema keys add")
	}
	return strings.TrimSpace(string(raw)), nil
}

func keysList(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	limit := in.Int("limit")
	var cursor *string
	if in.Changed("cursor") {
		cursor = new(in.String("cursor"))
	}
	return a.onLocalService(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.ListKeysWithResponse(ctx, &api.ListKeysParams{Limit: &limit, Cursor: cursor})
	})
}

func keysRemove(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	dryRun := in.Bool("dry-run")
	return a.onLocalService(ctx, in, func(ctx context.Context, client *api.ClientWithResponses, _ hosts.Host) (response, error) {
		return client.RemoveKeyWithResponse(ctx, in.Arg("name"), &api.RemoveKeyParams{DryRun: &dryRun})
	})
}
