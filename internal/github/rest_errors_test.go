package github

import (
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/markmals/hangar/internal/failure"
)

func TestRESTFailuresAreClassified(t *testing.T) {
	clock := newTestClock()
	reset := strconv.FormatInt(clock.Now().Add(90*time.Second).Unix(), 10)
	cases := []struct {
		name    string
		status  int
		header  map[string]string
		message string
		code    failure.Code
		details map[string]any
	}{
		{"server error", 500, nil, "Server Error", failure.Unavailable, map[string]any{"status": 500}},
		{"bad gateway", 502, nil, "", failure.Unavailable, map[string]any{"status": 502}},
		{"unavailable with Retry-After", 503, map[string]string{"Retry-After": "30"}, "", failure.Unavailable,
			map[string]any{"status": 503, "retryAfter": 30}},
		{"too many requests", 429, map[string]string{"Retry-After": "7"}, "slow down", failure.Unavailable,
			map[string]any{"status": 429, "retryAfter": 7}},
		{"primary rate limit", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": reset},
			"API rate limit exceeded for installation ID 4242.", failure.Unavailable,
			map[string]any{"status": 403, "retryAfter": 90}},
		{"secondary rate limit", 403, nil, "You have exceeded a secondary rate limit.", failure.Unavailable,
			map[string]any{"status": 403}},
		{"credential refused", 401, nil, "Bad credentials", failure.PreconditionFailed, map[string]any{"status": 401}},
		{"permission missing", 403, nil, "Resource not accessible by integration", failure.PreconditionFailed,
			map[string]any{"status": 403}},
		{"repository invisible", 404, nil, "Not Found", failure.NotFound, map[string]any{"repository": "markmals/hangar"}},
		{"unexpected answer", 422, nil, "Validation Failed", failure.Internal, map[string]any{"status": 422}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gh := newFakeGitHub(t, clock)
			gh.handle("GET /repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
				for key, value := range tc.header {
					w.Header().Set(key, value)
				}
				writeJSON(w, tc.status, map[string]string{"message": tc.message})
			})

			_, err := gh.client(t).GetRepository(t.Context(), "markmals", "hangar")

			failed := wantFailure(t, err, tc.code)
			if !maps.Equal(failed.Details, tc.details) {
				t.Errorf("details = %v, want %v", failed.Details, tc.details)
			}
			wantNoCredential(t, err, gh.credentials()...)
		})
	}
}

func TestCredentialRefusalSuggestsARepair(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	gh.handle("GET /repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
	})

	_, err := gh.client(t).GetRepository(t.Context(), "markmals", "hangar")

	failed := wantFailure(t, err, failure.PreconditionFailed)
	if failed.Message != "the App's credential was refused" || len(failed.Suggestions) == 0 {
		t.Errorf("failure = %q with suggestions %v, want the refusal and a repair", failed.Message, failed.Suggestions)
	}
}

func TestUnreachableGitHubIsUnavailable(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	rest := gh.client(t)
	gh.server.Close()

	_, err := rest.GetRepository(t.Context(), "markmals", "hangar")

	failed := wantFailure(t, err, failure.Unavailable)
	if _, ok := failed.Details["status"]; ok {
		t.Errorf("details = %v, want no status: nothing answered", failed.Details)
	}
}

// For any answer GitHub gives, a failure never carries the App's JWT or an
// installation token.
func TestNoFailureCarriesACredential(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	var mu sync.Mutex
	var status int
	var message string
	gh.handle("GET /repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Retry-After", "1")
		writeJSON(w, status, map[string]string{"message": message})
	})

	rapid.Check(t, func(rt *rapid.T) {
		mintFails := rapid.Bool().Draw(rt, "mintFails")
		answer := rapid.IntRange(400, 599).Draw(rt, "status")
		text := rapid.StringMatching(`[ -~]{0,60}`).Draw(rt, "message")
		mu.Lock()
		status, message = answer, text
		mu.Unlock()
		gh.mu.Lock()
		gh.mintStatus, gh.mintBody = 0, ""
		if mintFails {
			gh.mintStatus, gh.mintBody = answer, fmt.Sprintf(`{"message":%q}`, text)
		}
		gh.mu.Unlock()

		_, err := gh.client(t).GetRepository(t.Context(), "markmals", "hangar")

		if err == nil {
			rt.Fatalf("status %d did not fail", answer)
		}
		wantNoCredential(rt, err, gh.credentials()...)
	})
}
