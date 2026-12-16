package service

import (
	"context"
	"strings"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/actor"
	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/state"
)

// Authorize names the authorized key, for the SSH server. It reads the state
// database on every call, so a removed key is refused at once.
func (s *Service) Authorize(ctx context.Context, key gossh.PublicKey) (string, bool) {
	stored, found, err := s.state.KeyByFingerprint(ctx, gossh.FingerprintSHA256(key))
	if err != nil {
		s.logger.Error("could not read authorized keys", "error", err)
		return "", false
	}
	if !found || stored.Line != authorizedLine(key) {
		return "", false
	}
	return stored.Name, true
}

func authorizedLine(key gossh.PublicKey) string {
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(key)))
}

func (s server) ListKeys(ctx context.Context, request api.ListKeysRequestObject) (api.ListKeysResponseObject, error) {
	if _, err := localActor(ctx); err != nil {
		return nil, err
	}
	limit, err := pageLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	var after afterCursor
	if _, err := decodeCursor(request.Params.Cursor, &after); err != nil {
		return nil, err
	}
	keys, err := s.state.Keys(ctx, after.After, limit+1)
	if err != nil {
		return nil, err
	}
	page := keys[:min(limit, len(keys))]
	result := api.ListKeys200JSONResponse{Items: make([]api.Key, 0, len(page)), HasMore: len(keys) > limit}
	for _, key := range page {
		result.Items = append(result.Items, keyView(key))
	}
	if result.HasMore {
		result.NextCursor = encodeCursor(afterCursor{After: page[len(page)-1].Name})
	}
	return result, nil
}

func (s server) AddKey(ctx context.Context, request api.AddKeyRequestObject) (api.AddKeyResponseObject, error) {
	who, err := localActor(ctx)
	if err != nil {
		return nil, err
	}
	key, err := s.parseKey(request.Body.Name, request.Body.PublicKey, who)
	if err != nil {
		return nil, err
	}
	s.keys.Lock()
	defer s.keys.Unlock()
	if existing, found, err := s.conflictingKey(ctx, key); err != nil || found {
		if err == nil && existing.Name == key.Name && existing.Fingerprint == key.Fingerprint {
			return api.AddKey200JSONResponse(keyReceipt(existing, api.AlreadyAdded, nil, isSet(request.Params.DryRun), who)), nil
		}
		return nil, err
	}
	change := api.Change{Action: api.AddKey, Detail: "authorize " + key.Name + " (" + key.Fingerprint + ")"}
	if !isSet(request.Params.DryRun) {
		if err := s.state.AddKey(ctx, key); err != nil {
			return nil, err
		}
		if err := s.recordChange(ctx, who, key.Name, change); err != nil {
			return nil, err
		}
	}
	return api.AddKey200JSONResponse(keyReceipt(key, api.Added, []api.Change{change}, isSet(request.Params.DryRun), who)), nil
}

// parseKey validates the name and exactly one public key in authorized_keys
// format.
func (s *Service) parseKey(name, publicKey string, who actor.Actor) (state.Key, error) {
	if err := validName(name); err != nil {
		return state.Key{}, err
	}
	key, comment, _, rest, err := gossh.ParseAuthorizedKey([]byte(publicKey))
	if err != nil {
		return state.Key{}, failure.New(failure.InvalidArgument, "the public key is not in authorized_keys format: %v", err)
	}
	if strings.TrimSpace(string(rest)) != "" {
		return state.Key{}, failure.New(failure.InvalidArgument, "give exactly one public key; found more than one")
	}
	return state.Key{
		Name:        name,
		Type:        key.Type(),
		Fingerprint: gossh.FingerprintSHA256(key),
		Comment:     comment,
		Line:        authorizedLine(key),
		AddedAt:     s.now(),
		AddedBy:     who,
	}, nil
}

// conflictingKey returns the stored key with the same name or the same key.
// The same key under the same name is found without an error; any other
// match is a CONFLICT.
func (s *Service) conflictingKey(ctx context.Context, key state.Key) (state.Key, bool, error) {
	byName, found, err := s.state.KeyByName(ctx, key.Name)
	if err != nil {
		return state.Key{}, false, err
	}
	if found && byName.Fingerprint == key.Fingerprint {
		return byName, true, nil
	}
	if found {
		return byName, true, failure.New(failure.Conflict, "the name %s is taken by another key", key.Name).
			With("name", key.Name).With("fingerprint", byName.Fingerprint)
	}
	byKey, found, err := s.state.KeyByFingerprint(ctx, key.Fingerprint)
	if err != nil || !found {
		return state.Key{}, false, err
	}
	return byKey, true, failure.New(failure.Conflict, "this key is already authorized as %s", byKey.Name).
		With("name", byKey.Name).With("fingerprint", key.Fingerprint)
}

func (s server) RemoveKey(ctx context.Context, request api.RemoveKeyRequestObject) (api.RemoveKeyResponseObject, error) {
	who, err := localActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := validName(request.Name); err != nil {
		return nil, err
	}
	s.keys.Lock()
	defer s.keys.Unlock()
	key, found, err := s.state.KeyByName(ctx, request.Name)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, failure.New(failure.NotFound, "no key is named %s", request.Name).With("name", request.Name).
			Suggest("hangar keys list")
	}
	change := api.Change{Action: api.RemoveKey, Detail: "revoke " + key.Name}
	if !isSet(request.Params.DryRun) {
		if _, err := s.state.RemoveKey(ctx, key.Name); err != nil {
			return nil, err
		}
		if err := s.recordChange(ctx, who, key.Name, change); err != nil {
			return nil, err
		}
	}
	return api.RemoveKey200JSONResponse(keyReceipt(key, api.Removed, []api.Change{change}, isSet(request.Params.DryRun), who)), nil
}

func keyView(key state.Key) api.Key {
	return api.Key{
		Name:        key.Name,
		Type:        key.Type,
		Fingerprint: key.Fingerprint,
		Comment:     key.Comment,
		AddedAt:     key.AddedAt,
		AddedBy:     apiActor(key.AddedBy),
	}
}

func keyReceipt(key state.Key, outcome api.KeyReceiptOutcome, changes []api.Change, dryRun bool, who actor.Actor) api.KeyReceipt {
	if changes == nil {
		changes = []api.Change{}
	}
	return api.KeyReceipt{Target: key.Name, DryRun: dryRun, Outcome: outcome, Key: keyView(key), Changes: changes, Actor: apiActor(who)}
}
