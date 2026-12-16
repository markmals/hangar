package serve_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/serve"
)

func TestStartupRefusesABadConfigurationNamingTheProblem(t *testing.T) {
	cases := map[string]struct {
		config string
		names  string
	}{
		"no App": {
			config: "",
			names:  "github.app_client_id",
		},
		"unknown engine": {
			config: app + "[pool]\nengine = \"firecracker\"\n",
			names:  "pool.engine",
		},
		"missing private key": {
			config: app + "private_key_file = \"/nonexistent/github-app-key\"\n",
			names:  "/nonexistent/github-app-key",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
			err := serve.Run(context.Background(), path, os.Stderr)
			if !failure.Is(err, failure.InvalidArgument) {
				t.Fatalf("Run = %v, want INVALID_ARGUMENT", err)
			}
			if !strings.Contains(failure.As(err).Error()+describe(failure.As(err)), c.names) {
				t.Fatalf("failure does not name %s: %+v", c.names, failure.As(err))
			}
		})
	}
}

const app = "[github]\napp_client_id = \"Iv23li\"\ninstallation_id = 42\n"

func describe(f *failure.Error) string {
	var b strings.Builder
	for key, value := range f.Details {
		b.WriteString(key)
		b.WriteString("=")
		if s, ok := value.(string); ok {
			b.WriteString(s)
		}
		b.WriteString(" ")
	}
	return b.String()
}
