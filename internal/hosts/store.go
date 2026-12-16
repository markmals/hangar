package hosts

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/markmals/hangar/internal/failure"
)

const hostsFileHeader = "# The hosts `hangar hosts add` recorded. known_hosts beside this file is rewritten from it\n" +
	"# on every change; edit both with `hangar hosts add` and `hangar hosts remove`.\n\n"

type hostsFile struct {
	Hosts []hostRecord `toml:"hosts"`
}

type hostRecord struct {
	Name    string `toml:"name"`
	Address string `toml:"address"`
	Port    int    `toml:"port"`
	HostKey string `toml:"host_key"`
}

// HostsFile is Dir/hosts.toml.
func (s Store) HostsFile() string { return filepath.Join(s.Dir, "hosts.toml") }

// KnownHostsFile is Dir/known_hosts, the only known-hosts file the ssh client
// consults for hangar's connections.
func (s Store) KnownHostsFile() string { return filepath.Join(s.Dir, "known_hosts") }

// Load returns the recorded hosts sorted by name. A missing file is no hosts.
func (s Store) Load() ([]Host, error) {
	data, err := os.ReadFile(s.HostsFile())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, failure.New(failure.PreconditionFailed, "cannot read %s: %v", s.HostsFile(), err).With("file", s.HostsFile())
	}
	var file hostsFile
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&file); err != nil {
		return nil, s.invalid(err)
	}
	recorded := make([]Host, 0, len(file.Hosts))
	for _, r := range file.Hosts {
		h := Host{Name: r.Name, Kind: KindSSH, Address: r.Address, Port: r.Port, HostKey: r.HostKey}
		if err := validateRecord(h); err != nil {
			return nil, s.invalid(err)
		}
		recorded = append(recorded, h)
	}
	sortByName(recorded)
	return recorded, nil
}

// Put records a host, replacing one with the same name, and rewrites
// known_hosts.
func (s Store) Put(h Host) error {
	if err := validateRecord(h); err != nil {
		return err
	}
	h.Kind = KindSSH
	h.HostKey = canonicalKey(h.HostKey)
	recorded, err := s.Load()
	if err != nil {
		return err
	}
	recorded = slices.DeleteFunc(recorded, func(r Host) bool { return r.Name == h.Name })
	recorded = append(recorded, h)
	sortByName(recorded)
	return s.write(recorded)
}

// Remove forgets a recorded host and rewrites known_hosts. It reports whether
// the host was recorded.
func (s Store) Remove(name string) (bool, error) {
	recorded, err := s.Load()
	if err != nil {
		return false, err
	}
	kept := slices.DeleteFunc(slices.Clone(recorded), func(r Host) bool { return r.Name == name })
	if len(kept) == len(recorded) {
		return false, nil
	}
	return true, s.write(kept)
}

func (s Store) write(recorded []Host) error {
	file := hostsFile{Hosts: make([]hostRecord, len(recorded))}
	var knownHosts strings.Builder
	for i, h := range recorded {
		file.Hosts[i] = hostRecord{Name: h.Name, Address: h.Address, Port: h.Port, HostKey: h.HostKey}
		fmt.Fprintf(&knownHosts, "%s %s\n", KeyAlias(h.Name), h.HostKey)
	}
	encoded, err := toml.Marshal(file)
	if err != nil {
		return failure.New(failure.Internal, "encode %s: %v", s.HostsFile(), err)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return failure.New(failure.PreconditionFailed, "cannot create %s: %v", s.Dir, err).With("file", s.Dir)
	}
	if err := writeAtomically(s.HostsFile(), append([]byte(hostsFileHeader), encoded...)); err != nil {
		return err
	}
	return writeAtomically(s.KnownHostsFile(), []byte(knownHosts.String()))
}

// KeyAlias is the name a recorded host's key goes by in known_hosts, passed
// to ssh as HostKeyAlias so the key is looked up by host name, whatever the
// address and port.
func KeyAlias(name string) string { return "hangar-" + name }

func (s Store) invalid(err error) *failure.Error {
	return failure.New(failure.PreconditionFailed, "%s is not a valid hosts file: %v", s.HostsFile(), err).
		With("file", s.HostsFile()).
		Suggest(fmt.Sprintf("Fix or remove %s, then record hosts again with `hangar hosts add`", s.HostsFile()))
}

func writeAtomically(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return failure.New(failure.PreconditionFailed, "cannot write %s: %v", path, err).With("file", path)
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		return failure.New(failure.PreconditionFailed, "cannot write %s: %v", path, err).With("file", path)
	}
	return nil
}

func sortByName(list []Host) {
	slices.SortFunc(list, func(a, b Host) int { return strings.Compare(a.Name, b.Name) })
}
