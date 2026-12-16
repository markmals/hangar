package cli

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/markmals/hangar/internal/buildinfo"
	"github.com/markmals/hangar/internal/failure"
	"github.com/markmals/hangar/internal/registry"
)

func TestEveryDeclaredCommandHasAHandlerAndViceVersa(t *testing.T) {
	var declared []string
	for _, c := range registry.Commands() {
		declared = append(declared, c.ID)
	}
	handled := slices.Collect(maps.Keys(handlers))
	slices.Sort(declared)
	slices.Sort(handled)
	if !slices.Equal(declared, handled) {
		t.Errorf("handlers %v\ndeclared %v", handled, declared)
	}
}

func TestResultsAreJSONOnStdoutWithoutATerminal(t *testing.T) {
	o := invoke(t, "cli", "search", "enroll a repository")
	o.result(t)
	validateOutput(t, "cli.search", o)
}

func TestUsageErrorsPrintOneEnvelopeOnStderr(t *testing.T) {
	for name, args := range map[string][]string{
		"missing argument":  {"repos", "enable"},
		"unknown flag":      {"jobs", "list", "--bogus"},
		"bad flag value":    {"jobs", "list", "--limit", "many"},
		"bound violation":   {"jobs", "list", "--limit", "0"},
		"bad enum value":    {"cli", "search", "x", "--output", "yaml"},
		"pattern mismatch":  {"repos", "get", "not-a-repo"},
		"unknown command":   {"repos", "delete", "markmals/ref"},
		"unknown root word": {"deploy"},
		"extra argument":    {"context", "show", "now"},
	} {
		t.Run(name, func(t *testing.T) {
			failed := invoke(t, args...).failure(t, failure.InvalidArgument)
			if len(failed.Suggestions) == 0 {
				t.Error("no suggestions")
			}
		})
	}
}

func TestVersionPrintsTheBuildsVersion(t *testing.T) {
	got := invoke(t, "--version").result(t)
	if got["version"] != buildinfo.Version || got["commit"] != buildinfo.Commit || got["apiVersion"] != float64(buildinfo.APIVersion) {
		t.Errorf("version = %v", got)
	}
}

func TestHelpIsBriefAndNamesTheDiscoveryEntryPoints(t *testing.T) {
	o := invoke(t, "--help")
	if o.code != 0 {
		t.Fatalf("exit %d: %s", o.code, o.stderr)
	}
	for _, entry := range []string{"cli search", "schema", "docs search", "context show", "--version"} {
		if !strings.Contains(o.stdout, entry) {
			t.Errorf("help does not name %s", entry)
		}
	}
	if strings.Contains(o.stdout, "repos enable") && strings.Contains(o.stdout, "keys remove") {
		t.Error("help lists every command")
	}
	snapshot(t, "help-root.txt", tidy(o.stdout))
}

func TestGroupHelpListsItsOperations(t *testing.T) {
	o := invoke(t, "repos", "--help")
	for _, op := range []string{"list", "get", "enable", "disable"} {
		if !strings.Contains(o.stdout, op) {
			t.Errorf("repos help lacks %s", op)
		}
	}
	snapshot(t, "help-repos.txt", tidy(o.stdout))
}

func TestTextOutputRendersItemsAsATable(t *testing.T) {
	o := invoke(t, "cli", "search", "enroll a repository", "--output", "text")
	if o.code != 0 {
		t.Fatalf("exit %d: %s", o.code, o.stderr)
	}
	if strings.HasPrefix(strings.TrimSpace(o.stdout), "{") {
		t.Errorf("text output is JSON: %s", o.stdout)
	}
	for _, want := range []string{"COMMAND", "hangar repos enable <owner/repo>"} {
		if !strings.Contains(o.stdout, want) {
			t.Errorf("text output lacks %q:\n%s", want, o.stdout)
		}
	}
}

func TestTextOutputRendersObjectsAsKeysAndValues(t *testing.T) {
	o := invoke(t, "--version", "--output", "text")
	if !strings.Contains(o.stdout, "version: "+buildinfo.Version) {
		t.Errorf("text output:\n%s", o.stdout)
	}
}

func TestVersionRejectsAnUnknownOutputFormat(t *testing.T) {
	invoke(t, "--version", "--output", "yaml").failure(t, failure.InvalidArgument)
}

func TestAHandlerThatPanicsFailsAsInternal(t *testing.T) {
	original := handlers["cli.search"]
	t.Cleanup(func() { handlers["cli.search"] = original })
	handlers["cli.search"] = func(context.Context, *app, registry.Invocation) (any, error) { panic("boom") }
	failed := invoke(t, "cli", "search", "x").failure(t, failure.Internal)
	if !strings.Contains(failed.Message, "boom") {
		t.Errorf("message %q", failed.Message)
	}
}

func TestErrorsStayJSONWithTextOutput(t *testing.T) {
	invoke(t, "repos", "enable", "--output", "text").failure(t, failure.InvalidArgument)
}
