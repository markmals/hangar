package hosts_test

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
	"pgregory.net/rapid"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/hosts"
)

func TestFingerprintAndKeyTypeComeFromTheHostKey(t *testing.T) {
	key := newHostKey(t)
	parsed, _, _, _, err := gossh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		t.Fatal(err)
	}
	h := recorded("tangerine", "tangerine", 2222, key)

	if got, want := h.Fingerprint(), gossh.FingerprintSHA256(parsed); got != want {
		t.Errorf("Fingerprint() = %q, want %q", got, want)
	}
	if got := h.KeyType(); got != "ssh-ed25519" {
		t.Errorf("KeyType() = %q, want ssh-ed25519", got)
	}
}

func TestLocalHostHasNoFingerprintOrKeyType(t *testing.T) {
	local := hosts.Host{Name: hosts.LocalName, Kind: hosts.KindLocal, Socket: "/run/hangar/hangar.sock"}
	if local.Fingerprint() != "" || local.KeyType() != "" {
		t.Fatalf("local host: Fingerprint() = %q, KeyType() = %q; want both empty", local.Fingerprint(), local.KeyType())
	}
}

func TestKnownListsLocalFirstWhenItsSocketExists(t *testing.T) {
	dir, err := os.MkdirTemp("", "hk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "h.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })

	store := hosts.Store{Dir: t.TempDir()}
	tangerine := recorded("tangerine", "tangerine", 2222, newHostKey(t))
	alpha := recorded("alpha", "alpha", 2222, newHostKey(t))
	for _, h := range []hosts.Host{tangerine, alpha} {
		if err := store.Put(h); err != nil {
			t.Fatal(err)
		}
	}

	got, err := hosts.Known(store, socket)
	if err != nil {
		t.Fatal(err)
	}
	want := []hosts.Host{{Name: hosts.LocalName, Kind: hosts.KindLocal, Socket: socket}, alpha, tangerine}
	if !slices.Equal(got, want) {
		t.Fatalf("Known() = %+v, want %+v", got, want)
	}
}

func TestKnownOmitsLocalWithoutASocket(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "not-a-socket")
	if err := os.WriteFile(regular, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store := hosts.Store{Dir: dir}
	tangerine := recorded("tangerine", "tangerine", 2222, newHostKey(t))
	if err := store.Put(tangerine); err != nil {
		t.Fatal(err)
	}

	for _, socket := range []string{filepath.Join(dir, "missing.sock"), regular, ""} {
		got, err := hosts.Known(store, socket)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, []hosts.Host{tangerine}) {
			t.Errorf("Known(%q) = %+v, want only tangerine", socket, got)
		}
	}
}

var (
	local     = hosts.Host{Name: hosts.LocalName, Kind: hosts.KindLocal, Socket: "/run/hangar/hangar.sock"}
	tangerine = hosts.Host{Name: "tangerine", Kind: hosts.KindSSH, Address: "tangerine", Port: 2222}
	preview   = hosts.Host{Name: "preview", Kind: hosts.KindSSH, Address: "tangerine", Port: 2223}
)

func TestChoose(t *testing.T) {
	cases := []struct {
		name      string
		known     []hosts.Host
		flag, env string
		want      hosts.Host
		selection hosts.Selection
		code      failure.Code
	}{
		{name: "flag names a host", known: []hosts.Host{local, tangerine}, flag: "tangerine", want: tangerine, selection: hosts.ByFlag},
		{name: "environment names a host", known: []hosts.Host{local, tangerine}, env: "local", want: local, selection: hosts.ByEnvironment},
		{name: "flag wins over environment", known: []hosts.Host{local, tangerine}, flag: "local", env: "tangerine", want: local, selection: hosts.ByFlag},
		{name: "the only host", known: []hosts.Host{tangerine}, want: tangerine, selection: hosts.OnlyHost},
		{name: "several hosts and none named", known: []hosts.Host{local, tangerine, preview}, selection: hosts.Ambiguous, code: failure.InvalidArgument},
		{name: "no host known", selection: hosts.NoHosts, code: failure.PreconditionFailed},
		{name: "flag names no host", known: []hosts.Host{tangerine}, flag: "orange", selection: hosts.ByFlag, code: failure.NotFound},
		{name: "environment names no host", known: []hosts.Host{tangerine}, env: "orange", selection: hosts.ByEnvironment, code: failure.NotFound},
		{name: "flag names no host when none is known", flag: "orange", selection: hosts.ByFlag, code: failure.NotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, selection, err := hosts.Choose(c.known, c.flag, c.env)
			if selection != c.selection {
				t.Errorf("selection = %q, want %q", selection, c.selection)
			}
			if c.code == "" {
				if err != nil || got != c.want {
					t.Fatalf("Choose() = %+v, %v; want %+v", got, err, c.want)
				}
				return
			}
			if !failure.Is(err, c.code) {
				t.Fatalf("Choose() error = %v, want %s", err, c.code)
			}
		})
	}
}

func TestChooseAmbiguityListsTheHostsAndHowToNameOne(t *testing.T) {
	_, _, err := hosts.Choose([]hosts.Host{local, tangerine}, "", "")
	failed := failure.As(err)
	if got := failed.Details["hosts"]; !slices.Equal(got.([]string), []string{"local", "tangerine"}) {
		t.Errorf("details.hosts = %v, want [local tangerine]", got)
	}
	for _, name := range []string{"local", "tangerine"} {
		if !containsSubstring(failed.Suggestions, "--host "+name) {
			t.Errorf("suggestions %q name no `--host %s`", failed.Suggestions, name)
		}
	}
}

func TestChooseUnknownNameListsTheKnownHosts(t *testing.T) {
	_, _, err := hosts.Choose([]hosts.Host{local, tangerine}, "orange", "")
	failed := failure.As(err)
	if failed.Details["host"] != "orange" {
		t.Errorf("details.host = %v, want orange", failed.Details["host"])
	}
	if got := failed.Details["hosts"]; !slices.Equal(got.([]string), []string{"local", "tangerine"}) {
		t.Errorf("details.hosts = %v, want [local tangerine]", got)
	}
}

func TestChooseNoHostsSuggestsAddingOne(t *testing.T) {
	_, _, err := hosts.Choose(nil, "", "")
	if !containsSubstring(failure.As(err).Suggestions, "hangar hosts add") {
		t.Fatalf("suggestions = %q, want one naming `hangar hosts add`", failure.As(err).Suggestions)
	}
}

func TestChooseNeverPicksSilentlyAmongSeveralHosts(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		names := rapid.SliceOfNDistinct(rapid.StringMatching(`[a-z][a-z0-9-]{0,8}`), 2, 6, rapid.ID[string]).Draw(rt, "names")
		known := make([]hosts.Host, len(names))
		for i, name := range names {
			known[i] = hosts.Host{Name: name, Kind: hosts.KindSSH, Address: name, Port: 2222}
		}
		got, selection, err := hosts.Choose(known, "", "")
		if !failure.Is(err, failure.InvalidArgument) || selection != hosts.Ambiguous || got != (hosts.Host{}) {
			rt.Fatalf("Choose(%d hosts, none named) = %+v, %q, %v; want no host, ambiguous, INVALID_ARGUMENT", len(known), got, selection, err)
		}
	})
}

func TestForRead(t *testing.T) {
	cases := []struct {
		name      string
		known     []hosts.Host
		flag, env string
		want      []hosts.Host
		code      failure.Code
	}{
		{name: "none named asks every host", known: []hosts.Host{local, tangerine, preview}, want: []hosts.Host{local, tangerine, preview}},
		{name: "flag names one", known: []hosts.Host{local, tangerine}, flag: "tangerine", want: []hosts.Host{tangerine}},
		{name: "environment names one", known: []hosts.Host{local, tangerine}, env: "local", want: []hosts.Host{local}},
		{name: "flag wins over environment", known: []hosts.Host{local, tangerine}, flag: "local", env: "tangerine", want: []hosts.Host{local}},
		{name: "no host known", code: failure.PreconditionFailed},
		{name: "unknown name", known: []hosts.Host{tangerine}, env: "orange", code: failure.NotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := hosts.ForRead(c.known, c.flag, c.env)
			if c.code == "" {
				if err != nil || !slices.Equal(got, c.want) {
					t.Fatalf("ForRead() = %+v, %v; want %+v", got, err, c.want)
				}
				return
			}
			if !failure.Is(err, c.code) {
				t.Fatalf("ForRead() error = %v, want %s", err, c.code)
			}
		})
	}
}

func containsSubstring(list []string, part string) bool {
	return slices.ContainsFunc(list, func(s string) bool { return strings.Contains(s, part) })
}
