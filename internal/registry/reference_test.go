package registry

import (
	"os"
	"strings"
	"testing"

	"github.com/markmals/hangar/internal/failure"
)

func TestDocsCLIIsTheGeneratorsOutput(t *testing.T) {
	committed, err := os.ReadFile("../../docs/cli.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(committed) != Reference() {
		t.Error("docs/cli.md differs from the registry; run `mise run docs:cli`")
	}
}

func TestReferenceDocumentsEveryCommandAndCode(t *testing.T) {
	ref := Reference()
	for _, c := range Commands() {
		if !strings.Contains(ref, "### `hangar "+c.Name()+"`") {
			t.Errorf("no section for %s", c.Name())
		}
		for _, ex := range c.Examples {
			if !strings.Contains(ref, ex.Command) {
				t.Errorf("%s: example %q missing", c.ID, ex.Command)
			}
		}
	}
	for _, code := range failure.Codes {
		if !strings.Contains(ref, "`"+string(code)+"`") {
			t.Errorf("no row for %s", code)
		}
	}
	for _, env := range []string{"HANGAR_HOST", "HANGAR_SOCKET"} {
		if !strings.Contains(ref, "`"+env+"`") {
			t.Errorf("%s is not documented", env)
		}
	}
}
