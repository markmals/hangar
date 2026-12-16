package github

import (
	"net/http"
	"slices"
	"testing"
)

func TestListRepositoriesReadsEveryPageSortedByFullName(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	gh.handle("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("per_page"); got != "100" {
			t.Errorf("per_page = %q, want 100", got)
		}
		switch r.URL.Query().Get("page") {
		case "":
			next := gh.server.URL + "/installation/repositories?per_page=100&page=2"
			w.Header().Set("Link", `<`+next+`>; rel="next", <`+next+`>; rel="last"`)
			writeJSON(w, http.StatusOK, map[string]any{"total_count": 3, "repositories": []any{
				fakeRepository("markmals", "trove", 3, "private"),
				fakeRepository("markmals", "field-guide", 1, "private"),
			}})
		case "2":
			first := gh.server.URL + "/installation/repositories?per_page=100&page=1"
			w.Header().Set("Link", `<`+first+`>; rel="prev", <`+first+`>; rel="first"`)
			writeJSON(w, http.StatusOK, map[string]any{"total_count": 3, "repositories": []any{
				fakeRepository("markmals", "magic-passport", 2, "public"),
			}})
		default:
			t.Errorf("unexpected page %q", r.URL.Query().Get("page"))
		}
	})

	repos, err := gh.client(t).ListRepositories(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, repo := range repos {
		names = append(names, repo.FullName())
	}
	want := []string{"markmals/field-guide", "markmals/magic-passport", "markmals/trove"}
	if !slices.Equal(names, want) {
		t.Errorf("repositories = %v, want %v", names, want)
	}
}

func TestGetRepositoryReadsWhatEnrollmentDecidesOn(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	gh.handle("GET /repos/markmals/theme-parks", func(w http.ResponseWriter, r *http.Request) {
		repo := fakeRepository("markmals", "theme-parks", 77, "internal")
		repo["archived"] = true
		repo["default_branch"] = "trunk"
		writeJSON(w, http.StatusOK, repo)
	})

	repo, err := gh.client(t).GetRepository(t.Context(), "markmals", "theme-parks")
	if err != nil {
		t.Fatal(err)
	}

	want := Repository{Owner: "markmals", Name: "theme-parks", ID: 77, Visibility: "internal", Archived: true, DefaultBranch: "trunk"}
	if repo != want {
		t.Errorf("repository = %+v, want %+v", repo, want)
	}
}

func TestLatestRunnerVersionHasNoLeadingV(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	gh.handle("GET /repos/actions/runner/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"tag_name": "v2.330.0", "name": "v2.330.0"})
	})

	version, err := gh.client(t).LatestRunnerVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if version != "2.330.0" {
		t.Errorf("version = %q, want 2.330.0", version)
	}
}
