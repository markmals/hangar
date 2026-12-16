package service

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

func TestJobsListRunningFirstThenFinishedNewestFirstAcrossPages(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	ctx := context.Background()
	for i := range int64(5) {
		job := state.Job{Repository: "markmals/ref", JobID: jobIDOf(i + 1), Workflow: "CI", Name: "Check", RunID: 9, AcquiredAt: t0.Add(time.Duration(i) * time.Minute)}
		if _, err := h.store.InsertJob(ctx, job); err != nil {
			t.Fatalf("InsertJob: %v", err)
		}
	}
	h.store.StartJob(ctx, "markmals/ref", jobIDOf(2), "tangerine-00000002", "c2", t0.Add(10*time.Minute))
	h.store.FinishJob(ctx, "markmals/ref", jobIDOf(1), "succeeded", t0.Add(30*time.Minute))
	h.store.FinishJob(ctx, "markmals/ref", jobIDOf(3), "failed", t0.Add(20*time.Minute))
	h.store.StartJob(ctx, "markmals/ref", jobIDOf(4), "tangerine-00000004", "c4", t0.Add(11*time.Minute))
	h.store.FinishJob(ctx, "markmals/ref", jobIDOf(4), "canceled", t0.Add(40*time.Minute))
	h.clock.Advance(15 * time.Minute)
	want := []string{jobIDOf(5), jobIDOf(2), jobIDOf(4), jobIDOf(1), jobIDOf(3)}

	var got []api.Job
	target := "/v1/jobs?limit=2"
	for {
		var page api.JobPage
		h.ok(http.MethodGet, target, orion, nil, &page)
		got = append(got, page.Items...)
		if !page.HasMore {
			if page.NextCursor != nil {
				t.Fatalf("last page has a cursor: %+v", page)
			}
			break
		}
		target = "/v1/jobs?limit=2&cursor=" + url.QueryEscape(*page.NextCursor)
	}

	if len(got) != len(want) {
		t.Fatalf("jobs = %+v", got)
	}
	ids := map[int64]string{}
	jobs, _ := h.store.ListJobs(ctx, nil, 10)
	for _, job := range jobs {
		ids[job.ID] = job.JobID
	}
	for i := range want {
		if ids[got[i].Id] != want[i] {
			t.Fatalf("job %d = %s, want %s", i, ids[got[i].Id], want[i])
		}
	}
	running := got[1]
	if running.State != "running" || running.Runner == nil || *running.Runner != "tangerine-00000002" || running.DurationSeconds == nil || *running.DurationSeconds != 300 {
		t.Fatalf("running job = %+v", running)
	}
	finished := got[2]
	if finished.Result == nil || *finished.Result != "canceled" || *finished.DurationSeconds != 29*60 {
		t.Fatalf("finished job = %+v", finished)
	}
	if acquired := got[0]; acquired.StartedAt != nil || acquired.DurationSeconds != nil || acquired.Runner != nil {
		t.Fatalf("acquired job = %+v", acquired)
	}
}

func TestReposListPagesByFullNameAndFiltersEnrolled(t *testing.T) {
	h := newTestHarness(t)
	h.gh.workflows["markmals/trove"] = []github.WorkflowFile{{Path: ".github/workflows/ci.yml", HardcodedLabels: []string{"ubuntu-latest"}}}
	h.start()
	h.enable("markmals/ref", orion)
	h.enable("markmals/trove", orion)

	var names []string
	target := "/v1/repos?limit=2"
	for {
		var page api.RepositoryPage
		h.ok(http.MethodGet, target, orion, nil, &page)
		for _, repo := range page.Items {
			names = append(names, repo.Repository)
		}
		if !page.HasMore {
			break
		}
		target = "/v1/repos?limit=2&cursor=" + url.QueryEscape(*page.NextCursor)
	}
	want := []string{"markmals/boxie", "markmals/old", "markmals/ref", "markmals/site", "markmals/trove"}
	if len(names) != len(want) {
		t.Fatalf("repositories = %v", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("repositories = %v", names)
		}
	}

	var enrolled api.RepositoryPage
	h.ok(http.MethodGet, "/v1/repos?enrolled=true&limit=1", orion, nil, &enrolled)
	if len(enrolled.Items) != 1 || enrolled.Items[0].Repository != "markmals/ref" || !enrolled.HasMore {
		t.Fatalf("enrolled page = %+v", enrolled)
	}
	var rest api.RepositoryPage
	h.ok(http.MethodGet, "/v1/repos?enrolled=true&cursor="+url.QueryEscape(*enrolled.NextCursor), orion, nil, &rest)
	if len(rest.Items) != 1 || rest.Items[0].Repository != "markmals/trove" || rest.HasMore {
		t.Fatalf("second enrolled page = %+v", rest)
	}
	trove := rest.Items[0]
	if trove.Workflows.Usage != "hardcoded" || trove.Enrollment != "enabled" || trove.ScaleSetId == nil || trove.Jobs == nil {
		t.Fatalf("trove = %+v", trove)
	}
}

func TestGetRepoReportsEnrollmentScaleSetAndJobCounts(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	enabled := h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]
	h.deliver("markmals/ref", withStats(started("markmals/ref", 1, runner), 1, 1))

	var repo api.Repository
	h.ok(http.MethodGet, "/v1/repos/markmals/ref", orion, nil, &repo)

	if repo.Enrollment != "enabled" || repo.ScaleSetId == nil || *repo.ScaleSetId != *enabled.ScaleSet.Id || repo.Visibility != "private" {
		t.Fatalf("repo = %+v", repo)
	}
	if repo.Jobs == nil || repo.Jobs.Assigned != 1 || repo.Jobs.Running != 1 {
		t.Fatalf("jobs = %+v", repo.Jobs)
	}
	if repo.Workflows.Usage != "reads-variable" || len(repo.Workflows.Files) != 1 || repo.Workflows.Files[0].HardcodedLabels == nil {
		t.Fatalf("workflows = %+v", repo.Workflows)
	}

	var other api.Repository
	h.ok(http.MethodGet, "/v1/repos/markmals/boxie", orion, nil, &other)
	if other.Enrollment != "not-enrolled" || other.ScaleSetId != nil || other.Jobs != nil || other.Workflows.Usage != "reads-variable" {
		t.Fatalf("boxie = %+v", other)
	}
	h.fail(http.MethodGet, "/v1/repos/markmals/ghost", orion, nil, "NOT_FOUND", http.StatusNotFound)
}
