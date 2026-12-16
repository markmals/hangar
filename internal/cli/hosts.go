package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
	"github.com/markmals/hangar/internal/registry"
	"github.com/markmals/hangar/internal/transport"
)

type hostStatus struct {
	hostIdentity
	HostKeyType        *string `json:"hostKeyType"`
	HostKeyFingerprint *string `json:"hostKeyFingerprint"`
	serviceState
}

type hostList struct {
	Items      []hostStatus `json:"items"`
	HasMore    bool         `json:"hasMore"`
	NextCursor *string      `json:"nextCursor"`
}

type hostRecord struct {
	Name               string `json:"name"`
	Address            string `json:"address"`
	Port               int    `json:"port"`
	HostKeyType        string `json:"hostKeyType"`
	HostKeyFingerprint string `json:"hostKeyFingerprint"`
}

type serviceVersion struct {
	Version    string `json:"version"`
	APIVersion int    `json:"apiVersion"`
}

type hostReceipt struct {
	Target  string          `json:"target"`
	DryRun  bool            `json:"dryRun"`
	Outcome string          `json:"outcome"`
	Host    hostRecord      `json:"host"`
	Service *serviceVersion `json:"service"`
	Pool    *api.Pool       `json:"pool"`
	Caveats []string        `json:"caveats"`
}

func record(h hosts.Host) hostRecord {
	return hostRecord{Name: h.Name, Address: h.Address, Port: h.Port, HostKeyType: h.KeyType(), HostKeyFingerprint: h.Fingerprint()}
}

func status(h hosts.Host, state serviceState) hostStatus {
	s := hostStatus{hostIdentity: identity(h), serviceState: state}
	if h.Kind == hosts.KindSSH {
		s.HostKeyType, s.HostKeyFingerprint = new(h.KeyType()), new(h.Fingerprint())
	}
	return s
}

func hostsList(ctx context.Context, a *app, _ registry.Invocation) (any, error) {
	known, err := a.known()
	if err != nil {
		return nil, err
	}
	list := hostList{Items: []hostStatus{}}
	for i, state := range a.reachAll(ctx, known) {
		list.Items = append(list.Items, status(known[i], state))
	}
	return list, nil
}

func hostsGet(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	known, err := a.known()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(known, func(h hosts.Host) bool { return h.Name == in.Arg("name") })
	if i < 0 {
		return nil, unknownHost(in.Arg("name"))
	}
	return status(known[i], a.reachAll(ctx, known[i:i+1])[0]), nil
}

func unknownHost(name string) *failure.Error {
	return failure.New(failure.NotFound, "no host named %q", name).With("host", name).Suggest("hangar hosts list")
}

// hostsAdd proves the connection to a host before recording it.
func hostsAdd(ctx context.Context, a *app, in registry.Invocation) (any, error) {
	name, address, port := in.Arg("name"), in.String("address"), in.Int("port")
	if name == hosts.LocalName {
		return nil, failure.New(failure.InvalidArgument, "`local` names this machine's own service; choose another name").
			With("argument", "name").Suggest("hangar schema hosts add")
	}
	store, err := a.store()
	if err != nil {
		return nil, err
	}
	previous, err := recordedAs(store, name, address, port)
	if err != nil {
		return nil, err
	}
	probe, err := transport.ProbeHost(ctx, name, address, port, a.ssh())
	if err != nil {
		return nil, err
	}
	h := hosts.Host{Name: name, Kind: hosts.KindSSH, Address: address, Port: port, HostKey: probe.HostKey}
	if err := checkHostKey(h, in.String("fingerprint"), previous); err != nil {
		return nil, err
	}
	receipt := hostReceipt{
		Target: name, DryRun: in.Bool("dry-run"), Outcome: "added", Host: record(h),
		Service: &serviceVersion{probe.Info.Version, probe.Info.ApiVersion}, Pool: &probe.Info.Pool, Caveats: []string{},
	}
	if previous != nil {
		receipt.Outcome = "already-added"
	} else if !receipt.DryRun {
		if err := store.Put(h); err != nil {
			return nil, err
		}
	}
	if in.String("fingerprint") == "" {
		receipt.Caveats = append(receipt.Caveats, fmt.Sprintf(
			"compare %s with the hostKeyFingerprint `hangar context show` reports on %s; if they differ, run `hangar hosts remove %s`",
			h.Fingerprint(), name, name))
	}
	return receipt, nil
}

// recordedAs is the host already recorded under the name, if any. Recorded
// with another address or port, it is a CONFLICT: adding never moves a host.
func recordedAs(store hosts.Store, name, address string, port int) (*hosts.Host, error) {
	recorded, err := store.Load()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(recorded, func(h hosts.Host) bool { return h.Name == name })
	if i < 0 {
		return nil, nil
	}
	if previous := recorded[i]; previous.Address != address || previous.Port != port {
		return nil, failure.New(failure.Conflict, "%s is recorded with address %s and port %d", name, previous.Address, previous.Port).
			With("host", name).With("address", previous.Address).With("port", previous.Port).
			Suggest("hangar hosts remove " + name)
	}
	return &recorded[i], nil
}

// checkHostKey refuses a presented host key that differs from the expected
// fingerprint or from the key recorded for the host before.
func checkHostKey(h hosts.Host, expected string, previous *hosts.Host) error {
	presented := h.Fingerprint()
	if expected != "" && expected != presented {
		return failure.New(failure.PreconditionFailed, "%s presented host key %s, not %s", h.Name, presented, expected).
			With("host", h.Name).With("reason", "host-key-mismatch").With("expected", expected).With("presented", presented).
			Suggest("On " + h.Name + ", hangar context show reports the fingerprint to pass")
	}
	if previous != nil && previous.Fingerprint() != presented {
		return failure.New(failure.PreconditionFailed, "%s presented host key %s, not the recorded %s", h.Name, presented, previous.Fingerprint()).
			With("host", h.Name).With("reason", "host-key-changed").With("expected", previous.Fingerprint()).With("presented", presented).
			Suggest("hangar hosts remove "+h.Name, fmt.Sprintf("hangar hosts add %s --address %s --port %d --fingerprint <hostKeyFingerprint from hangar context show on %s>", h.Name, h.Address, h.Port, h.Name))
	}
	return nil
}

func hostsRemove(_ context.Context, a *app, in registry.Invocation) (any, error) {
	name := in.Arg("name")
	if name == hosts.LocalName {
		return nil, failure.New(failure.NotFound, "`local` is this machine's own service, not a recorded host").
			With("host", name).Suggest("hangar hosts list")
	}
	store, err := a.store()
	if err != nil {
		return nil, err
	}
	recorded, err := store.Load()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(recorded, func(h hosts.Host) bool { return h.Name == name })
	if i < 0 {
		return nil, unknownHost(name)
	}
	receipt := hostReceipt{Target: name, DryRun: in.Bool("dry-run"), Outcome: "removed", Host: record(recorded[i]), Caveats: []string{}}
	if !receipt.DryRun {
		if _, err := store.Remove(name); err != nil {
			return nil, err
		}
	}
	return receipt, nil
}
