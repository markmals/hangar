// Package hosts knows the hosts this machine can drive: its own service's
// socket, named "local", when it exists, and the hosts recorded in
// ~/.config/hangar/hosts.toml by `hosts add`. It also chooses which host a
// command uses.
package hosts

import (
	"fmt"
	"os"
	"slices"
	"strings"

	gossh "golang.org/x/crypto/ssh"

	"github.com/markmals/hangar/internal/failure"
)

// Kind says how a host is reached.
type Kind string

const (
	// KindLocal is this machine's service, reached through its Unix socket.
	KindLocal Kind = "local"
	// KindSSH is a recorded host, reached through the system ssh client.
	KindSSH Kind = "ssh"
)

// LocalName is the name of this machine's own service.
const LocalName = "local"

// Host is a machine running a hangar service.
type Host struct {
	Name string
	Kind Kind
	// Socket is the Unix socket of a local host.
	Socket string
	// Address and Port reach a recorded host's SSH server. Address is
	// anything ssh accepts: a name from ~/.ssh/config, name.local, a MagicDNS
	// name or an IP address.
	Address string
	Port    int
	// HostKey is the host key the service presented when the host was
	// recorded, in authorized_keys format ("ssh-ed25519 AAAA...").
	HostKey string
}

// Fingerprint is the SHA256 fingerprint of a recorded host's key, as
// "SHA256:..."; empty for a local host.
func (h Host) Fingerprint() string {
	key, ok := h.publicKey()
	if !ok {
		return ""
	}
	return gossh.FingerprintSHA256(key)
}

// KeyType is the algorithm of a recorded host's key, such as "ssh-ed25519";
// empty for a local host.
func (h Host) KeyType() string {
	key, ok := h.publicKey()
	if !ok {
		return ""
	}
	return key.Type()
}

func (h Host) publicKey() (gossh.PublicKey, bool) {
	key, err := parseHostKey(h.HostKey)
	return key, err == nil
}

// Store is the hosts file and the known_hosts file hangar keeps in Dir,
// ~/.config/hangar by default. known_hosts is derived from hosts.toml: every
// write rewrites it, so the two never disagree.
type Store struct {
	Dir string
}

// Known returns this machine's hosts: local first when a socket exists at
// socket, then the recorded hosts by name.
func Known(store Store, socket string) ([]Host, error) {
	recorded, err := store.Load()
	if err != nil {
		return nil, err
	}
	if !isSocket(socket) {
		return recorded, nil
	}
	return append([]Host{{Name: LocalName, Kind: KindLocal, Socket: socket}}, recorded...), nil
}

func isSocket(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

// Selection says why a host was chosen.
type Selection string

const (
	ByFlag        Selection = "flag"
	ByEnvironment Selection = "environment"
	OnlyHost      Selection = "only-host"
	Ambiguous     Selection = "ambiguous"
	NoHosts       Selection = "none"
)

// Choose picks the one host a single-host command uses: the --host flag, else
// $HANGAR_HOST, else the only known host. It never picks silently among
// several: with more than one known host and none named it returns
// INVALID_ARGUMENT listing them, with no host known PRECONDITION_FAILED, and
// for a name no host has NOT_FOUND. The Selection is returned with the error
// too, for `context show`.
func Choose(known []Host, flag, env string) (Host, Selection, error) {
	if name, selection := named(flag, env); name != "" {
		h, err := find(known, name, selection)
		return h, selection, err
	}
	switch len(known) {
	case 0:
		return Host{}, NoHosts, noHosts()
	case 1:
		return known[0], OnlyHost, nil
	}
	hostNames := names(known)
	err := failure.New(failure.InvalidArgument, "%d hosts are known and none is named: %s", len(known), strings.Join(hostNames, ", ")).
		With("hosts", hostNames)
	for _, name := range hostNames {
		err.Suggest(fmt.Sprintf("Repeat the command with --host %s", name))
	}
	return Host{}, Ambiguous, err
}

// ForRead returns the hosts a fanout read asks: the named one (flag, then
// env) or, when none is named, every known host. No known host is
// PRECONDITION_FAILED; an unknown name is NOT_FOUND.
func ForRead(known []Host, flag, env string) ([]Host, error) {
	if name, selection := named(flag, env); name != "" {
		h, err := find(known, name, selection)
		if err != nil {
			return nil, err
		}
		return []Host{h}, nil
	}
	if len(known) == 0 {
		return nil, noHosts()
	}
	return known, nil
}

func named(flag, env string) (string, Selection) {
	if flag != "" {
		return flag, ByFlag
	}
	return env, ByEnvironment
}

func find(known []Host, name string, selection Selection) (Host, error) {
	if i := slices.IndexFunc(known, func(h Host) bool { return h.Name == name }); i >= 0 {
		return known[i], nil
	}
	err := failure.New(failure.NotFound, "no host is named %q", name).
		With("host", name).
		With("hosts", names(known)).
		Suggest("hangar context show")
	if selection == ByEnvironment {
		err.Message = fmt.Sprintf("HANGAR_HOST names %q, but no host has that name", name)
		err.Suggest("unset HANGAR_HOST")
	}
	return Host{}, err
}

func noHosts() *failure.Error {
	return failure.New(failure.PreconditionFailed, "no host is known: this machine runs no hangar service and has recorded no host").
		With("hosts", []string{}).
		Suggest("hangar hosts add <name> --address <address>")
}

func names(known []Host) []string {
	list := make([]string, len(known))
	for i, h := range known {
		list[i] = h.Name
	}
	return list
}
