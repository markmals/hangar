package github

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/failure"
)

// noRetries makes the scaleset module report a failed answer at once
// instead of retrying it with backoff.
func noRetries(ctx context.Context) context.Context {
	return scaleset.WithRequestRetry(ctx, func(c *scaleset.RetryConfig) { c.Max = 0 })
}

func TestGetFindsTheScaleSetByNameInTheDefaultRunnerGroupWithItsStatistics(t *testing.T) {
	fa := newFakeActions(t)
	fa.addScaleSet("markmals/trove", 7, "tangerine")

	set, err := fa.client(t).Get(t.Context(), "markmals/trove", "tangerine")
	if err != nil {
		t.Fatal(err)
	}

	if set == nil || set.ID != 7 || set.Name != "tangerine" {
		t.Fatalf("Get = %+v, want scale set 7 named tangerine", set)
	}
	if set.Statistics == nil || *set.Statistics != fakeStatistics {
		t.Errorf("statistics = %+v, want %+v", set.Statistics, fakeStatistics)
	}
	query := fa.last(t, http.MethodGet, "/runnerscalesets").query
	if query.Get("runnerGroupId") != "1" || query.Get("name") != "tangerine" {
		t.Errorf("query = %v, want runnerGroupId=1 and name=tangerine", query)
	}
}

func TestGetOfAMissingScaleSetIsNil(t *testing.T) {
	fa := newFakeActions(t)

	set, err := fa.client(t).Get(t.Context(), "markmals/trove", "tangerine")

	if err != nil || set != nil {
		t.Errorf("Get = %+v, %v; want nil, nil", set, err)
	}
}

func TestCreateRegistersTheNameAsItsOnlyLabelWithSelfUpdateDisabled(t *testing.T) {
	fa := newFakeActions(t)

	set, err := fa.client(t).Create(t.Context(), "markmals/trove", "tangerine")
	if err != nil {
		t.Fatal(err)
	}

	if set != (ScaleSet{ID: 40, Name: "tangerine"}) {
		t.Errorf("Create = %+v, want scale set 40 named tangerine", set)
	}
	var sent scaleset.RunnerScaleSet
	if err := json.Unmarshal(fa.last(t, http.MethodPost, "/runnerscalesets").body, &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Name != "tangerine" || sent.RunnerGroupID != 1 || !sent.RunnerSetting.DisableUpdate {
		t.Errorf("created %+v, want name tangerine in runner group 1 with self-update disabled", sent)
	}
	if want := []scaleset.Label{{Type: "System", Name: "tangerine"}}; !slices.Equal(sent.Labels, want) {
		t.Errorf("labels = %v, want %v", sent.Labels, want)
	}
}

func TestDeleteRemovesTheScaleSet(t *testing.T) {
	fa := newFakeActions(t)
	fa.addScaleSet("markmals/trove", 7, "tangerine")
	sets := fa.client(t)

	if err := sets.Delete(t.Context(), "markmals/trove", 7); err != nil {
		t.Fatal(err)
	}

	if set, err := sets.Get(t.Context(), "markmals/trove", "tangerine"); err != nil || set != nil {
		t.Errorf("after Delete, Get = %+v, %v; want nil, nil", set, err)
	}
}

func TestDeletingAMissingScaleSetSucceeds(t *testing.T) {
	fa := newFakeActions(t)

	if err := fa.client(t).Delete(noRetries(t.Context()), "markmals/trove", 7); err != nil {
		t.Errorf("Delete of a missing scale set = %v, want nil", err)
	}
}

func TestSessionCarriesTheScaleSetsMessages(t *testing.T) {
	fa := newFakeActions(t)
	session, err := fa.client(t).OpenSession(t.Context(), "markmals/trove", 7, "tangerine-host")
	if err != nil {
		t.Fatal(err)
	}
	var opened scaleset.RunnerScaleSetSession
	_ = json.Unmarshal(fa.last(t, http.MethodPost, "/runnerscalesets/7/sessions").body, &opened)
	if opened.OwnerName != "tangerine-host" {
		t.Errorf("session owner = %q, want tangerine-host", opened.OwnerName)
	}
	if stats := session.Statistics(); stats == nil || *stats != fakeStatistics {
		t.Errorf("Statistics = %+v, want %+v", stats, fakeStatistics)
	}

	idle, err := session.GetMessage(t.Context(), 5, 2)
	if err != nil || idle != nil {
		t.Fatalf("idle poll = %+v, %v; want nil, nil", idle, err)
	}
	poll := fa.last(t, http.MethodGet, "/queue/markmals/trove")
	if poll.query.Get("lastMessageId") != "5" || poll.header.Get(scaleset.HeaderScaleSetMaxCapacity) != "2" {
		t.Errorf("poll asked with %v and capacity %q, want lastMessageId=5 and capacity 2",
			poll.query, poll.header.Get(scaleset.HeaderScaleSetMaxCapacity))
	}

	fa.queueMessage(6, map[string]any{"messageType": "JobAvailable", "runnerRequestId": 11})
	message, err := session.GetMessage(t.Context(), 5, 2)
	if err != nil || message == nil || message.MessageID != 6 || len(message.JobAvailableMessages) != 1 {
		t.Fatalf("poll = %+v, %v; want message 6 with one available job", message, err)
	}

	acquired, err := session.AcquireJobs(t.Context(), []int64{11, 12})
	if err != nil || !slices.Equal(acquired, []int64{11}) {
		t.Errorf("AcquireJobs = %v, %v; want [11]", acquired, err)
	}
	if err := session.DeleteMessage(t.Context(), 6); err != nil {
		t.Errorf("DeleteMessage: %v", err)
	}
	fa.last(t, http.MethodDelete, "/queue/markmals/trove/6")
	if err := session.Close(t.Context()); err != nil {
		t.Errorf("Close: %v", err)
	}
	fa.last(t, http.MethodDelete, "/runnerscalesets/7/sessions/"+fakeSessionID)
}

func TestOpenSessionHeldByAnotherProcessIsAConflict(t *testing.T) {
	fa := newFakeActions(t)
	fa.failWith(injectedFailure{method: http.MethodPost, suffix: "/sessions", status: http.StatusConflict,
		body: `{"typeName":"TaskAgentSessionConflictException","message":"The scale set already has an active session"}`})

	_, err := fa.client(t).OpenSession(noRetries(t.Context()), "markmals/trove", 7, "tangerine-host")

	failed := wantFailure(t, err, failure.Conflict)
	if failed.Details["repository"] != "markmals/trove" || failed.Details["scaleSetId"] != 7 {
		t.Errorf("details = %v, want the repository and scale set", failed.Details)
	}
}

func TestJITConfigGeneratesARunnerInTheWorkFolder(t *testing.T) {
	fa := newFakeActions(t)

	config, err := fa.client(t).JITConfig(t.Context(), "markmals/trove", 7, "tangerine-0a1b2c3d")
	if err != nil {
		t.Fatal(err)
	}

	if config != "ZmFrZS1qaXQtY29uZmln" {
		t.Errorf("JITConfig = %q, want the encoded configuration", config)
	}
	var setting scaleset.RunnerScaleSetJitRunnerSetting
	_ = json.Unmarshal(fa.last(t, http.MethodPost, "/runnerscalesets/7/generatejitconfig").body, &setting)
	if setting != (scaleset.RunnerScaleSetJitRunnerSetting{Name: "tangerine-0a1b2c3d", WorkFolder: "_work"}) {
		t.Errorf("setting = %+v, want the runner name and work folder _work", setting)
	}
}

func TestEachRepositoryGetsOneClient(t *testing.T) {
	fa := newFakeActions(t)
	sets := fa.client(t)

	for _, repository := range []string{"markmals/trove", "markmals/trove", "markmals/field-guide"} {
		if _, err := sets.Get(t.Context(), repository, "tangerine"); err != nil {
			t.Fatal(err)
		}
	}

	if trove, guide := fa.registrationsFor("markmals/trove"), fa.registrationsFor("markmals/field-guide"); trove != 1 || guide != 1 {
		t.Errorf("registrations: trove %d, field-guide %d; want one each", trove, guide)
	}
}

func TestScaleSetFailuresAreClassified(t *testing.T) {
	cases := []struct {
		name    string
		inject  injectedFailure
		code    failure.Code
		details map[string]any
	}{
		{"credential refused", injectedFailure{method: "POST", suffix: "/access_tokens", status: 401, body: `{"message":"Bad credentials"}`},
			failure.PreconditionFailed, map[string]any{"status": 401}},
		{"installation missing", injectedFailure{method: "POST", suffix: "/access_tokens", status: 404, body: `{"message":"Not Found"}`},
			failure.PreconditionFailed, map[string]any{"status": 404}},
		{"repository invisible", injectedFailure{method: "POST", suffix: "/registration-token", status: 404, body: `{"message":"Not Found"}`},
			failure.NotFound, map[string]any{"repository": "markmals/trove"}},
		{"permission missing", injectedFailure{method: "POST", suffix: "/registration-token", status: 403,
			body: `{"message":"Resource not accessible by integration"}`}, failure.PreconditionFailed, map[string]any{"status": 403}},
		{"service unavailable", injectedFailure{method: "GET", suffix: "/runnerscalesets", status: 503, header: map[string]string{"Retry-After": "20"}},
			failure.Unavailable, map[string]any{"status": 503, "retryAfter": 20}},
		{"too many requests", injectedFailure{method: "GET", suffix: "/runnerscalesets", status: 429, header: map[string]string{"Retry-After": "3"}},
			failure.Unavailable, map[string]any{"status": 429, "retryAfter": 3}},
		{"rate limit spent", injectedFailure{method: "POST", suffix: "/registration-token", status: 403,
			header: map[string]string{"X-RateLimit-Remaining": "0"}, body: `{"message":"API rate limit exceeded"}`},
			failure.Unavailable, map[string]any{"status": 403}},
		{"unexpected answer", injectedFailure{method: "GET", suffix: "/runnerscalesets", status: 400, body: `{"message":"bad"}`},
			failure.Internal, map[string]any{"status": 400}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fa := newFakeActions(t)
			fa.failWith(tc.inject)

			_, err := fa.client(t).Get(noRetries(t.Context()), "markmals/trove", "tangerine")

			failed := wantFailure(t, err, tc.code)
			if !maps.Equal(failed.Details, tc.details) {
				t.Errorf("details = %v, want %v", failed.Details, tc.details)
			}
			wantNoCredential(t, err, fa.credentials()...)
		})
	}
}

func TestUnreachableScaleSetServiceIsUnavailable(t *testing.T) {
	fa := newFakeActions(t)
	sets := fa.client(t)
	fa.server.Close()

	_, err := sets.Get(noRetries(t.Context()), "markmals/trove", "tangerine")

	failed := wantFailure(t, err, failure.Unavailable)
	if _, ok := failed.Details["status"]; ok {
		t.Errorf("details = %v, want no status: nothing answered", failed.Details)
	}
}

func TestSessionFailuresAreClassified(t *testing.T) {
	fa := newFakeActions(t)
	session, err := fa.client(t).OpenSession(t.Context(), "markmals/trove", 7, "tangerine-host")
	if err != nil {
		t.Fatal(err)
	}
	fa.failWith(injectedFailure{method: "GET", suffix: "/queue/markmals/trove", status: 502})

	_, err = session.GetMessage(noRetries(t.Context()), 0, 1)

	failed := wantFailure(t, err, failure.Unavailable)
	if failed.Details["status"] != 502 {
		t.Errorf("details = %v, want status 502", failed.Details)
	}
	wantNoCredential(t, err, fa.credentials()...)
}
