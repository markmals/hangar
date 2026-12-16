package github

import (
	"net/http"
	"reflect"
	"testing"
)

func TestClassifyWorkflow(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		reads    bool
		hardcode []string
	}{
		{
			name:    "reads the variable with GitHub's label as fallback",
			content: "jobs:\n  test:\n    runs-on: ${{ vars.LINUX_RUNNER || 'ubuntu-latest' }}\n",
			reads:   true,
		},
		{
			name:     "hardcoded string",
			content:  "jobs:\n  test:\n    runs-on: ubuntu-latest\n",
			hardcode: []string{"ubuntu-latest"},
		},
		{
			name:     "hardcoded list",
			content:  "jobs:\n  test:\n    runs-on: [ubuntu-24.04, x64]\n",
			hardcode: []string{"ubuntu-24.04"},
		},
		{
			name:    "another variable's fallback is an expression, not a hardcoded label",
			content: "jobs:\n  test:\n    runs-on: ${{ vars.OTHER_RUNNER || 'ubuntu-latest' }}\n",
		},
		{
			name: "matrix labels are not runs-on literals",
			content: "jobs:\n  test:\n    strategy:\n      matrix:\n        os: [ubuntu-latest, macos-latest]\n" +
				"    runs-on: ${{ matrix.os }}\n",
		},
		{
			name:    "a literal with an expression in it is not hardcoded",
			content: "jobs:\n  test:\n    runs-on: ubuntu-${{ matrix.version }}\n",
		},
		{
			name:    "other labels are ignored",
			content: "jobs:\n  mac:\n    runs-on: macos-15\n  own:\n    runs-on: [self-hosted, linux]\n",
		},
		{
			name: "every job's labels, once each, sorted",
			content: "jobs:\n  a:\n    runs-on: ubuntu-latest\n  b:\n    runs-on: ubuntu-22.04\n" +
				"  c:\n    runs-on: [ubuntu-latest]\n  d:\n    runs-on: ${{ vars.LINUX_RUNNER }}\n",
			reads:    true,
			hardcode: []string{"ubuntu-22.04", "ubuntu-latest"},
		},
		{
			name:    "reading the variable outside runs-on still reads it",
			content: "env:\n  RUNNER: ${{ vars.LINUX_RUNNER }}\njobs:\n  test:\n    runs-on: macos-15\n",
			reads:   true,
		},
		{
			name: "reading the variable in a step's with reads it",
			content: "jobs:\n  test:\n    runs-on: macos-15\n    steps:\n      - uses: ./.github/actions/setup\n" +
				"        with:\n          runner: ${{ vars.LINUX_RUNNER }}\n",
			reads: true,
		},
		{
			name: "reading the variable in a run script reads it",
			content: "jobs:\n  test:\n    runs-on: macos-15\n    steps:\n      - run: |\n          echo start\n" +
				"          echo \"${{ vars.LINUX_RUNNER }}\"\n",
			reads: true,
		},
		{
			name:    "runs-on reading only the variable reads it",
			content: "jobs:\n  test:\n    runs-on: ${{ vars.LINUX_RUNNER }}\n",
			reads:   true,
		},
		{
			name:    "expression property and variable names are case-insensitive",
			content: "jobs:\n  test:\n    runs-on: ${{ VARS.linux_runner }}\n",
			reads:   true,
		},
		{
			name:     "a commented-out read is not a read",
			content:  "jobs:\n  test:\n    # runs-on: ${{ vars.LINUX_RUNNER }}\n    runs-on: ubuntu-latest\n",
			hardcode: []string{"ubuntu-latest"},
		},
		{
			name:    "a key that spells the reference is not a read",
			content: "env:\n  vars.LINUX_RUNNER: macos-15\njobs:\n  test:\n    runs-on: macos-15\n",
		},
		{
			name:    "a file that is not YAML reads nothing",
			content: "jobs: [\n  runs-on: ${{ vars.LINUX_RUNNER }}\n",
		},
		{
			name:    "an empty file reads nothing and names no runner",
			content: "",
		},
		{
			name:    "a variable whose name starts with the pool's does not read it",
			content: "jobs:\n  test:\n    runs-on: ${{ vars.LINUX_RUNNER_ARCH }}\n",
		},
		{
			name:    "a reusable workflow call names no runner",
			content: "jobs:\n  call:\n    uses: ./.github/workflows/build.yml\n",
		},
	}
	reads := variableReference("LINUX_RUNNER")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyWorkflow(".github/workflows/ci.yml", []byte(tc.content), reads)

			want := WorkflowFile{Path: ".github/workflows/ci.yml", ReadsVariable: tc.reads, HardcodedLabels: tc.hardcode}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("classifyWorkflow = %+v, want %+v", got, want)
			}
		})
	}
}

func serveWorkflowFile(gh *fakeGitHub, file, content string) {
	gh.handle("GET /repos/markmals/trove/contents/.github/workflows/"+file, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/vnd.github.raw+json" {
			writeJSON(w, http.StatusOK, map[string]string{"content": "not the raw file"})
			return
		}
		_, _ = w.Write([]byte(content))
	})
}

func TestWorkflowsListsFilesThatReadTheVariableOrHardcodeALabel(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	entry := func(name, kind string) map[string]string {
		return map[string]string{"name": name, "path": ".github/workflows/" + name, "type": kind}
	}
	gh.handle("GET /repos/markmals/trove/contents/.github/workflows", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, []any{
			entry("release.yaml", "file"), entry("ci.yml", "file"), entry("docs.yml", "file"),
			entry("README.md", "file"), entry("templates", "dir"),
		})
	})
	serveWorkflowFile(gh, "ci.yml", "jobs:\n  test:\n    runs-on: ${{ vars.LINUX_RUNNER || 'ubuntu-latest' }}\n")
	serveWorkflowFile(gh, "release.yaml", "jobs:\n  publish:\n    runs-on: ubuntu-latest\n")
	serveWorkflowFile(gh, "docs.yml", "jobs:\n  build:\n    runs-on: macos-15\n")
	serveWorkflowFile(gh, "README.md", "runs-on: ubuntu-latest and vars.LINUX_RUNNER\n")

	files, err := gh.client(t).Workflows(t.Context(), "markmals", "trove", "LINUX_RUNNER")
	if err != nil {
		t.Fatal(err)
	}

	want := []WorkflowFile{
		{Path: ".github/workflows/ci.yml", ReadsVariable: true},
		{Path: ".github/workflows/release.yaml", HardcodedLabels: []string{"ubuntu-latest"}},
	}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("workflows = %+v, want %+v", files, want)
	}
}

func TestWorkflowsOfARepositoryWithoutAWorkflowsDirectoryAreNone(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())

	files, err := gh.client(t).Workflows(t.Context(), "markmals", "trove", "LINUX_RUNNER")

	if err != nil || len(files) != 0 {
		t.Errorf("Workflows = %v, %v; want none, nil", files, err)
	}
}

func TestWorkflowNameIsTheFilesName(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	serveWorkflowFile(gh, "ci.yml", "name: Build and test\non: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n")

	name, err := gh.client(t).WorkflowName(t.Context(), "markmals", "trove", ".github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}

	if name != "Build and test" {
		t.Errorf("name = %q, want %q", name, "Build and test")
	}
}

func TestWorkflowNameOfAnUnnamedWorkflowIsItsPath(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	serveWorkflowFile(gh, "ci.yml", "on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n")

	name, err := gh.client(t).WorkflowName(t.Context(), "markmals", "trove", ".github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}

	if name != ".github/workflows/ci.yml" {
		t.Errorf("name = %q, want the path", name)
	}
}
