package registry

import (
	"slices"
	"testing"

	"pgregory.net/rapid"
)

func topHit(t *testing.T, intent string) string {
	t.Helper()
	results := Search(intent, 5)
	if len(results.Items) == 0 {
		t.Fatalf("%q matched nothing", intent)
	}
	return results.Items[0].ID
}

func TestSearchRanksEnrollmentFirstForRunningJobsOnTheHost(t *testing.T) {
	if got := topHit(t, "run a repository's jobs on tangerine"); got != "repos.enable" {
		t.Errorf("top hit %s, want repos.enable", got)
	}
}

func TestSearchRanksDisableFirstForTakingARepositoryOut(t *testing.T) {
	if got := topHit(t, "take a repository out"); got != "repos.disable" {
		t.Errorf("top hit %s, want repos.disable", got)
	}
}

func TestSearchReportsTheExactCommandAndItsEffects(t *testing.T) {
	hit := Search("enroll a repository", 1).Items[0]
	if hit.Command != "hangar repos enable <owner/repo>" || hit.Runs != Host || !hit.Mutates || hit.Effects == "" {
		t.Errorf("hit = %+v", hit)
	}
}

func TestSearchCommandLinesNameRequiredFlags(t *testing.T) {
	c, _ := Lookup("hosts.add")
	if got := c.Usage(); got != "hangar hosts add <name> --address <address>" {
		t.Errorf("usage = %q", got)
	}
}

func TestSearchWithNothingMatchingReturnsNoItems(t *testing.T) {
	results := Search("zyzzyva quokka", 5)
	if len(results.Items) != 0 || results.HasMore {
		t.Errorf("results = %+v", results)
	}
}

func TestSearchResultsAreBoundedRankedAndDeterministic(t *testing.T) {
	var vocabulary []string
	for _, c := range Commands() {
		vocabulary = append(vocabulary, Terms(c.Summary+" "+c.Description)...)
	}
	vocabulary = append(vocabulary, "zyzzyva", "the", "a")
	rapid.Check(t, func(t *rapid.T) {
		words := rapid.SliceOfN(rapid.SampledFrom(vocabulary), 1, 6).Draw(t, "words")
		limit := rapid.IntRange(1, 50).Draw(t, "limit")
		intent := ""
		for _, w := range words {
			intent += w + " "
		}
		results := Search(intent, limit)
		if len(results.Items) > limit {
			t.Fatalf("%d items for limit %d", len(results.Items), limit)
		}
		if results.HasMore != (len(Search(intent, 50).Items) > limit) {
			t.Fatalf("hasMore = %v with %d matches for limit %d", results.HasMore, len(Search(intent, 50).Items), limit)
		}
		for i, hit := range results.Items {
			if hit.Score <= 0 || hit.Score > 1 {
				t.Fatalf("score %v outside (0, 1]", hit.Score)
			}
			if i > 0 && hit.Score > results.Items[i-1].Score {
				t.Fatalf("items not ranked by score: %v", results.Items)
			}
		}
		if again := Search(intent, limit); !slices.Equal(again.Items, results.Items) {
			t.Fatalf("the same intent ranked differently")
		}
	})
}

func TestTermsDropStopWordsAndFoldInflections(t *testing.T) {
	got := Terms("Running the repositories' jobs")
	want := []string{"run", "repository", "job"}
	if !slices.Equal(got, want) {
		t.Errorf("Terms = %v, want %v", got, want)
	}
	for _, pair := range [][2]string{{"enabled", "enable"}, {"statuses", "status"}, {"processes", "process"}, {"images", "image"}} {
		if !slices.Equal(Terms(pair[0]), Terms(pair[1])) {
			t.Errorf("%s and %s differ: %v %v", pair[0], pair[1], Terms(pair[0]), Terms(pair[1]))
		}
	}
}

func TestSuggestNamesCloseCommandsThenSearch(t *testing.T) {
	got := Suggest([]string{"repos", "delete"})
	want := []string{"hangar schema repos disable", `hangar cli search "repos delete"`}
	if !slices.Equal(got, want) {
		t.Errorf("Suggest = %v, want %v", got, want)
	}
}
