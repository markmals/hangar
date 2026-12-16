package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/registry"
	"github.com/markmals/hangar/internal/sshserver/sshservertest"
)

var update = flag.Bool("update", false, "rewrite the snapshots in testdata/")

// pollInterval keeps `repos disable --wait` tests fast.
const pollInterval = 5 * time.Millisecond

func TestMain(m *testing.M) {
	// Fang reads the help width once, from the terminal or this variable.
	os.Setenv("__FANG_TEST_WIDTH", "100")
	os.Exit(m.Run())
}

// outcome is what one in-process run of the command printed.
type outcome struct {
	code   int
	stdout string
	stderr string
}

// testEnv is an environment with no hosts: an empty configuration directory
// and a local socket path where nothing listens.
type testEnv struct {
	vars      map[string]string
	configDir string
	stdin     string
	// id and ssh are this machine's SSH identity and the ssh command that
	// offers only it, once a test serves or records an SSH host.
	id  *sshservertest.Identity
	ssh []string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	return &testEnv{
		vars:      map[string]string{"HANGAR_SOCKET": filepath.Join(dir, "no-service.sock")},
		configDir: filepath.Join(dir, "config"),
	}
}

func (e *testEnv) run(t *testing.T, args ...string) outcome {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, Env{
		Stdin:        strings.NewReader(e.stdin),
		Stdout:       &stdout,
		Stderr:       &stderr,
		Getenv:       func(key string) string { return e.vars[key] },
		ConfigDir:    e.configDir,
		SSH:          e.ssh,
		PollInterval: pollInterval,
	})
	return outcome{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func invoke(t *testing.T, args ...string) outcome {
	t.Helper()
	return newTestEnv(t).run(t, args...)
}

// result decodes stdout after checking the run succeeded and printed nothing
// on stderr.
func (o outcome) result(t *testing.T) map[string]any {
	t.Helper()
	if o.code != 0 || o.stderr != "" {
		t.Fatalf("exit %d, stderr %s", o.code, o.stderr)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(o.stdout), &v); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, o.stdout)
	}
	return v
}

// failure decodes the one error envelope on stderr after checking the exit
// status matches its code and stdout is empty.
func (o outcome) failure(t *testing.T, code failure.Code) *failure.Error {
	t.Helper()
	if o.stdout != "" {
		t.Errorf("stdout is not empty: %s", o.stdout)
	}
	validate(t, registry.ErrorSchema(), o.stderr)
	var envelope failure.Envelope
	decoder := json.NewDecoder(strings.NewReader(o.stderr))
	if err := decoder.Decode(&envelope); err != nil {
		t.Fatalf("stderr is not an envelope: %v\n%s", err, o.stderr)
	}
	if decoder.More() {
		t.Errorf("stderr holds more than one JSON value: %s", o.stderr)
	}
	if envelope.Error.Code != code {
		t.Fatalf("code %s, want %s: %s", envelope.Error.Code, code, o.stderr)
	}
	if o.code != code.ExitStatus() {
		t.Errorf("exit %d, want %d", o.code, code.ExitStatus())
	}
	return envelope.Error
}

func validate(t *testing.T, schema map[string]any, text string) {
	t.Helper()
	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("mem://schema.json", doc); err != nil {
		t.Fatal(err)
	}
	compiled, err := compiler.Compile("mem://schema.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		t.Fatalf("not JSON: %v\n%s", err, text)
	}
	if err := compiled.Validate(value); err != nil {
		t.Errorf("output does not obey its schema: %v\n%s", err, text)
	}
}

// validateOutput checks stdout against the command's declared result schema.
func validateOutput(t *testing.T, id string, o outcome) {
	t.Helper()
	c, _ := registry.Lookup(id)
	schema, err := registry.OutputSchema(c)
	if err != nil {
		t.Fatal(err)
	}
	validate(t, schema, o.stdout)
}

// tidy drops the padding Fang leaves at the ends of help lines, which is
// layout, not content.
func tidy(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
}

func snapshot(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("%s changed (run with -update to accept):\n%s", path, got)
	}
}
