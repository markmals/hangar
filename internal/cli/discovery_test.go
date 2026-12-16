package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/markmals/hangar"
	"github.com/markmals/hangar/internal/failure"
)

func items(t *testing.T, result map[string]any) []map[string]any {
	t.Helper()
	list, ok := result["items"].([]any)
	if !ok {
		t.Fatalf("no items: %v", result)
	}
	var out []map[string]any
	for _, item := range list {
		out = append(out, item.(map[string]any))
	}
	return out
}

func TestCLISearchRanksEnrollmentFirstForRunningJobsOnTangerine(t *testing.T) {
	o := invoke(t, "cli", "search", "run a repository's jobs on tangerine")
	if got := items(t, o.result(t))[0]["id"]; got != "repos.enable" {
		t.Errorf("top hit %v, want repos.enable", got)
	}
	validateOutput(t, "cli.search", o)
}

func TestCLISearchRanksDisableFirstForTakingARepositoryOut(t *testing.T) {
	o := invoke(t, "cli", "search", "take", "a", "repository", "out")
	if got := items(t, o.result(t))[0]["id"]; got != "repos.disable" {
		t.Errorf("top hit %v, want repos.disable", got)
	}
}

func TestCLISearchIsBoundedByLimit(t *testing.T) {
	result := invoke(t, "cli", "search", "repository", "--limit", "1").result(t)
	if len(items(t, result)) != 1 || result["hasMore"] != true {
		t.Errorf("result = %v", result)
	}
}

func TestSchemaPrintsTheCommandsContract(t *testing.T) {
	o := invoke(t, "schema", "repos", "enable")
	o.result(t)
	validateOutput(t, "schema", o)
	snapshot(t, "schema-repos-enable.golden", o.stdout)
}

func TestSchemaAcceptsACommandID(t *testing.T) {
	if got := invoke(t, "schema", "repos.disable").result(t)["id"]; got != "repos.disable" {
		t.Errorf("id = %v", got)
	}
}

func TestSchemaOfAnUnknownCommandSuggestsCloseOnes(t *testing.T) {
	failed := invoke(t, "schema", "repos", "delete").failure(t, failure.NotFound)
	if !slices.Contains(failed.Suggestions, "hangar schema repos disable") {
		t.Errorf("suggestions %v", failed.Suggestions)
	}
	if failed.Details["command"] != "repos delete" {
		t.Errorf("details %v", failed.Details)
	}
}

func TestDocsSearchFindsPassagesInShippedDocuments(t *testing.T) {
	o := invoke(t, "docs", "search", "exit statuses")
	found := items(t, o.result(t))
	validateOutput(t, "docs.search", o)
	if len(found) == 0 || found[0]["path"] != "docs/cli.md" {
		t.Fatalf("items = %v", found)
	}
	if excerpt := strings.ToLower(found[0]["excerpt"].(string)); !strings.Contains(excerpt, "exit") || !strings.Contains(excerpt, "status") {
		t.Errorf("excerpt %q does not show the match", excerpt)
	}
}

func TestDocsSearchSkipsDirectoryReadmes(t *testing.T) {
	for _, item := range items(t, invoke(t, "docs", "search", "frontmatter directory file", "--limit", "50").result(t)) {
		if strings.HasSuffix(item["path"].(string), "README.md") {
			t.Errorf("found %v", item["path"])
		}
	}
}

func TestDocsSearchTitlesComeFromFrontmatterOrHeading(t *testing.T) {
	titles := map[string]any{}
	for _, item := range items(t, invoke(t, "docs", "search", "hangar", "--limit", "50").result(t)) {
		titles[item["path"].(string)] = item["title"]
	}
	if titles["VISION.md"] != "A Vision for Hangar" || titles["docs/cli.md"] != "hangar command reference" {
		t.Errorf("titles = %v", titles)
	}
}

func TestDocsShowPrintsADocument(t *testing.T) {
	o := invoke(t, "docs", "show", "docs/cli.md")
	got := o.result(t)
	validateOutput(t, "docs.show", o)
	want, _ := hangar.Docs.ReadFile("docs/cli.md")
	if got["content"] != string(want) || got["title"] != "hangar command reference" {
		t.Errorf("document = %v", got["title"])
	}
}

func TestDocsShowOfAnUnknownPathIsNotFound(t *testing.T) {
	failed := invoke(t, "docs", "show", "guides/readme.md").failure(t, failure.NotFound)
	if len(failed.Suggestions) == 0 {
		t.Error("no suggestions")
	}
	invoke(t, "docs", "show", "guides/README.md").failure(t, failure.NotFound)
}

func TestKeysAddWithoutALocalServiceIsAPreconditionFailure(t *testing.T) {
	env := newTestEnv(t)
	env.stdin = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHfj mark@mac\n"
	failed := env.run(t, "keys", "add", "mark-mac", "--public-key", "-").failure(t, failure.PreconditionFailed)
	if !slices.ContainsFunc(failed.Suggestions, func(s string) bool { return strings.HasPrefix(s, "ssh ") }) {
		t.Errorf("suggestions %v do not say to run it on the host", failed.Suggestions)
	}
}
