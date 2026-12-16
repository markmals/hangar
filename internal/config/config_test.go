package config_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/config"
)

func TestShippedConfigurationNeedsTheAppNamed(t *testing.T) {
	_, err := config.Load(filepath.Join("..", "..", "deploy", "config.toml"))
	if err == nil {
		t.Fatal("the shipped configuration names no App, so loading it must fail")
	}
	if !strings.Contains(err.Error(), "github.app_client_id") {
		t.Fatalf("error does not name the missing key: %v", err)
	}
}

func TestDefaultsFillEverythingButTheApp(t *testing.T) {
	cfg, err := config.Parse([]byte(appSection))
	if err != nil {
		t.Fatal(err)
	}
	want := config.Config{
		GitHub: config.GitHub{AppClientID: "Iv23li", InstallationID: 42, Owner: "markmals"},
		Service: config.Service{
			Socket:    config.DefaultSocket,
			StateDir:  "/var/lib/hangar",
			StopGrace: 10 * time.Minute,
		},
		SSH: config.SSH{Listen: ":2222"},
		Pool: config.Pool{
			Label:       "tangerine",
			Variable:    "LINUX_RUNNER",
			Engine:      "docker",
			Slots:       2,
			MemoryBytes: 6 << 30,
			CPUs:        10,
			Processes:   4096,
			JobTimeout:  6 * time.Hour,
			Image:       "hangar-runner",
			Network:     "hangar-runners",
		},
	}
	if cfg != want {
		t.Fatalf("defaults\n got %+v\nwant %+v", cfg, want)
	}
}

func TestShippedFileParsesToTheDefaultsOnceTheAppIsNamed(t *testing.T) {
	shipped := readFile(t, filepath.Join("..", "..", "deploy", "config.toml"))
	shipped = strings.Replace(shipped, `app_client_id = ""`, `app_client_id = "Iv23li"`, 1)
	shipped = strings.Replace(shipped, `installation_id = 0`, `installation_id = 42`, 1)
	fromFile, err := config.Parse([]byte(shipped))
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := config.Parse([]byte(appSection))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "linux" {
		// The shipped file is the .deb's, so it names the Linux socket.
		fromFile.Service.Socket = config.DefaultSocket
	}
	if fromFile != defaults {
		t.Fatalf("deploy/config.toml drifted from the defaults\nfile     %+v\ndefaults %+v", fromFile, defaults)
	}
}

func TestInvalidValuesAreRejectedWithTheirKey(t *testing.T) {
	cases := map[string]string{
		"pool.slots":       "[pool]\nslots = 0\n",
		"pool.memory":      "[pool]\nmemory = \"6 lots\"\n",
		"pool.job_timeout": "[pool]\njob_timeout = \"forever\"\n",
		"pool.label":       "[pool]\nlabel = \"Has Spaces\"\n",
		"pool.cpus":        "[pool]\ncpus = -1\n",
		"unknown":          "[pool]\nflavour = \"vanilla\"\n",
	}
	for key, body := range cases {
		t.Run(key, func(t *testing.T) {
			_, err := config.Parse([]byte(appSection + body))
			if err == nil {
				t.Fatal("accepted")
			}
			if key != "unknown" && !strings.Contains(err.Error(), key) {
				t.Fatalf("error does not name %s: %v", key, err)
			}
		})
	}
}

func TestPrivateKeyFileDefaultsToTheSystemdCredential(t *testing.T) {
	cfg, err := config.Parse([]byte(appSection))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CREDENTIALS_DIRECTORY", "/run/credentials/hangar.service")
	if got := cfg.GitHub.PrivateKeyPath(); got != "/run/credentials/hangar.service/github-app-key" {
		t.Fatalf("PrivateKeyPath = %q", got)
	}
	cfg.GitHub.PrivateKeyFile = "/etc/hangar/key.pem"
	if got := cfg.GitHub.PrivateKeyPath(); got != "/etc/hangar/key.pem" {
		t.Fatalf("PrivateKeyPath = %q", got)
	}
}

const appSection = "[github]\napp_client_id = \"Iv23li\"\ninstallation_id = 42\n"

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
