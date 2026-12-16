package hosts_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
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

func newHostKey(t testing.TB) string {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := gossh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(key)))
}

func recorded(name, address string, port int, hostKey string) hosts.Host {
	return hosts.Host{Name: name, Kind: hosts.KindSSH, Address: address, Port: port, HostKey: hostKey}
}

func TestStoreRoundTripsHostsSortedByName(t *testing.T) {
	store := hosts.Store{Dir: filepath.Join(t.TempDir(), "hangar")}
	tangerine := recorded("tangerine", "tangerine.local", 2222, newHostKey(t))
	preview := recorded("preview", "100.64.0.7", 2223, newHostKey(t))

	for _, h := range []hosts.Host{tangerine, preview} {
		if err := store.Put(h); err != nil {
			t.Fatalf("Put(%s): %v", h.Name, err)
		}
	}

	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := []hosts.Host{preview, tangerine}
	if !slices.Equal(got, want) {
		t.Fatalf("Load() = %+v, want %+v", got, want)
	}
}

func TestLoadWithoutHostsFileIsNoHosts(t *testing.T) {
	got, err := hosts.Store{Dir: t.TempDir()}.Load()
	if err != nil || len(got) != 0 {
		t.Fatalf("Load() = %v, %v; want no hosts", got, err)
	}
}

func TestPutReplacesHostWithSameName(t *testing.T) {
	store := hosts.Store{Dir: t.TempDir()}
	if err := store.Put(recorded("tangerine", "tangerine", 2222, newHostKey(t))); err != nil {
		t.Fatal(err)
	}
	replacement := recorded("tangerine", "tangerine.local", 2223, newHostKey(t))
	if err := store.Put(replacement); err != nil {
		t.Fatal(err)
	}

	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []hosts.Host{replacement}) {
		t.Fatalf("Load() = %+v, want only %+v", got, replacement)
	}
}

func TestPutStoresHostKeyWithoutItsComment(t *testing.T) {
	store := hosts.Store{Dir: t.TempDir()}
	key := newHostKey(t)
	if err := store.Put(recorded("tangerine", "tangerine", 2222, key+" root@tangerine")); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got[0].HostKey != key {
		t.Fatalf("HostKey = %q, want %q", got[0].HostKey, key)
	}
}

func TestRemoveReportsWhetherHostWasRecorded(t *testing.T) {
	store := hosts.Store{Dir: t.TempDir()}
	if err := store.Put(recorded("tangerine", "tangerine", 2222, newHostKey(t))); err != nil {
		t.Fatal(err)
	}

	removed, err := store.Remove("tangerine")
	if err != nil || !removed {
		t.Fatalf("Remove(tangerine) = %v, %v; want true", removed, err)
	}
	removed, err = store.Remove("tangerine")
	if err != nil || removed {
		t.Fatalf("second Remove(tangerine) = %v, %v; want false", removed, err)
	}
	if got, _ := store.Load(); len(got) != 0 {
		t.Fatalf("Load() after Remove = %+v, want no hosts", got)
	}
}

func TestKnownHostsHoldsOneAliasLinePerRecordedHost(t *testing.T) {
	store := hosts.Store{Dir: t.TempDir()}
	tangerineKey, previewKey := newHostKey(t), newHostKey(t)
	for _, h := range []hosts.Host{
		recorded("tangerine", "tangerine", 2222, tangerineKey),
		recorded("preview", "tangerine", 2223, previewKey),
	} {
		if err := store.Put(h); err != nil {
			t.Fatal(err)
		}
	}

	want := "hangar-preview " + previewKey + "\nhangar-tangerine " + tangerineKey + "\n"
	if got := readFile(t, store.KnownHostsFile()); got != want {
		t.Fatalf("known_hosts =\n%s\nwant\n%s", got, want)
	}

	if _, err := store.Remove("preview"); err != nil {
		t.Fatal(err)
	}
	want = "hangar-tangerine " + tangerineKey + "\n"
	if got := readFile(t, store.KnownHostsFile()); got != want {
		t.Fatalf("known_hosts after Remove =\n%s\nwant\n%s", got, want)
	}
}

func TestStoreFilesLiveInDir(t *testing.T) {
	store := hosts.Store{Dir: "/home/mark/.config/hangar"}
	if got := store.HostsFile(); got != "/home/mark/.config/hangar/hosts.toml" {
		t.Errorf("HostsFile() = %q", got)
	}
	if got := store.KnownHostsFile(); got != "/home/mark/.config/hangar/known_hosts" {
		t.Errorf("KnownHostsFile() = %q", got)
	}
}

func TestKnownHostsNeverDisagreesWithHostsFile(t *testing.T) {
	keys := []string{newHostKey(t), newHostKey(t), newHostKey(t)}
	rapid.Check(t, func(rt *rapid.T) {
		store := hosts.Store{Dir: t.TempDir()}
		for range rapid.IntRange(1, 12).Draw(rt, "operations") {
			name := rapid.SampledFrom([]string{"a", "b", "tangerine", "preview-2"}).Draw(rt, "name")
			if rapid.Bool().Draw(rt, "put") {
				h := recorded(name, "host-"+name, rapid.IntRange(1, 65535).Draw(rt, "port"),
					rapid.SampledFrom(keys).Draw(rt, "key"))
				if err := store.Put(h); err != nil {
					rt.Fatalf("Put: %v", err)
				}
			} else if _, err := store.Remove(name); err != nil {
				rt.Fatalf("Remove: %v", err)
			}

			loaded, err := store.Load()
			if err != nil {
				rt.Fatalf("Load: %v", err)
			}
			var want strings.Builder
			for _, h := range loaded {
				fmt.Fprintf(&want, "hangar-%s %s\n", h.Name, h.HostKey)
			}
			if got := readFileIfExists(rt, store.KnownHostsFile()); got != want.String() {
				rt.Fatalf("known_hosts =\n%s\nhosts.toml says\n%s", got, want.String())
			}
		}
	})
}

func TestPutRefusesInvalidHosts(t *testing.T) {
	key := newHostKey(t)
	cases := map[string]hosts.Host{
		"reserved name":         recorded("local", "tangerine", 2222, key),
		"empty name":            recorded("", "tangerine", 2222, key),
		"uppercase name":        recorded("Tangerine", "tangerine", 2222, key),
		"name with space":       recorded("tan gerine", "tangerine", 2222, key),
		"empty address":         recorded("tangerine", "", 2222, key),
		"address as ssh option": recorded("tangerine", "-oProxyCommand=sh", 2222, key),
		"address with space":    recorded("tangerine", "tangerine local", 2222, key),
		"port zero":             recorded("tangerine", "tangerine", 0, key),
		"port too large":        recorded("tangerine", "tangerine", 65536, key),
		"no host key":           recorded("tangerine", "tangerine", 2222, ""),
		"garbage host key":      recorded("tangerine", "tangerine", 2222, "ssh-ed25519 notbase64"),
		"two host keys":         recorded("tangerine", "tangerine", 2222, key+"\n"+key),
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			store := hosts.Store{Dir: t.TempDir()}
			err := store.Put(h)
			if !failure.Is(err, failure.InvalidArgument) {
				t.Fatalf("Put(%+v) = %v, want INVALID_ARGUMENT", h, err)
			}
			if _, statErr := os.Stat(store.HostsFile()); !os.IsNotExist(statErr) {
				t.Fatalf("a refused Put wrote %s", store.HostsFile())
			}
		})
	}
}

func TestLoadRefusesMalformedHostsFile(t *testing.T) {
	cases := map[string]string{
		"not toml":      "[[hosts]\nname=",
		"unknown key":   "[[hosts]]\nname = \"tangerine\"\naddress = \"tangerine\"\nport = 2222\nhost_key = \"" + newHostKey(t) + "\"\ncolour = \"orange\"\n",
		"invalid entry": "[[hosts]]\nname = \"local\"\naddress = \"tangerine\"\nport = 2222\nhost_key = \"" + newHostKey(t) + "\"\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			store := hosts.Store{Dir: t.TempDir()}
			if err := os.WriteFile(store.HostsFile(), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := store.Load()
			if !failure.Is(err, failure.PreconditionFailed) {
				t.Fatalf("Load() = %v, want PRECONDITION_FAILED", err)
			}
			if got := failure.As(err).Details["file"]; got != store.HostsFile() {
				t.Fatalf("details.file = %v, want %s", got, store.HostsFile())
			}
		})
	}
}

func readFile(t testing.TB, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func readFileIfExists(t *rapid.T, path string) string {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
