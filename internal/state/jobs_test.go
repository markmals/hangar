package state

import (
	"testing"
	"time"
)

func acquiredJob(repository string, requestID int64, at time.Time) Job {
	return Job{
		Repository:  repository,
		RequestID:   requestID,
		JobID:       "job-" + repository,
		Workflow:    "CI",
		WorkflowRef: repository + "/.github/workflows/ci.yml@refs/heads/main",
		Name:        "Check",
		RunID:       2025,
		AcquiredAt:  at,
	}
}

func insertJob(t *testing.T, store *Store, job Job) int64 {
	t.Helper()
	id, err := store.InsertJob(ctx, job)
	if err != nil {
		t.Fatalf("InsertJob: %v", err)
	}
	return id
}

func TestRequestIDIsUniquePerRepository(t *testing.T) {
	store := openStore(t)
	insertJob(t, store, acquiredJob("markmals/ref", 1, t0))
	if _, err := store.InsertJob(ctx, acquiredJob("markmals/ref", 1, t0)); err == nil {
		t.Fatal("a second job with the same request ID in the same repository was inserted")
	}
	insertJob(t, store, acquiredJob("markmals/trove", 1, t0))
}

func TestJobMovesFromAcquiredToRunningToFinished(t *testing.T) {
	store := openStore(t)
	insertJob(t, store, acquiredJob("markmals/ref", 1, t0))

	if err := store.StartJob(ctx, "markmals/ref", 1, "tangerine-0a1b2c3d", "c1", t0.Add(time.Minute)); err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	if err := store.FinishJob(ctx, "markmals/ref", 1, "succeeded", t0.Add(3*time.Minute)); err != nil {
		t.Fatalf("FinishJob: %v", err)
	}
	// A redelivered JobStarted must not reopen a finished job.
	if err := store.StartJob(ctx, "markmals/ref", 1, "tangerine-ffffffff", "c2", t0.Add(4*time.Minute)); err != nil {
		t.Fatalf("StartJob again: %v", err)
	}
	if err := store.FinishJob(ctx, "markmals/ref", 1, "failed", t0.Add(5*time.Minute)); err != nil {
		t.Fatalf("FinishJob again: %v", err)
	}

	job, found, err := store.Job(ctx, "markmals/ref", 1)
	if err != nil || !found {
		t.Fatalf("Job = %v, %v", found, err)
	}
	if job.State != JobFinished || job.Result != "succeeded" || job.Runner != "tangerine-0a1b2c3d" || job.Container != "c1" {
		t.Fatalf("job = %+v", job)
	}
	if !job.StartedAt.Equal(t0.Add(time.Minute)) || !job.FinishedAt.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("job times = %v, %v", job.StartedAt, job.FinishedAt)
	}
}

func TestInterruptUnfinishedFinishesOnlyUnfinishedJobs(t *testing.T) {
	store := openStore(t)
	insertJob(t, store, acquiredJob("markmals/ref", 1, t0))
	insertJob(t, store, acquiredJob("markmals/ref", 2, t0))
	insertJob(t, store, acquiredJob("markmals/ref", 3, t0))
	store.StartJob(ctx, "markmals/ref", 2, "tangerine-00000002", "c2", t0)
	store.FinishJob(ctx, "markmals/ref", 3, "succeeded", t0)

	count, err := store.InterruptUnfinished(ctx, t0.Add(time.Hour))
	if err != nil || count != 2 {
		t.Fatalf("InterruptUnfinished = %d, %v", count, err)
	}
	for requestID, result := range map[int64]string{1: "interrupted", 2: "interrupted", 3: "succeeded"} {
		job, _, _ := store.Job(ctx, "markmals/ref", requestID)
		if job.State != JobFinished || job.Result != result {
			t.Fatalf("job %d = %s/%s, want finished/%s", requestID, job.State, job.Result, result)
		}
	}
}

func TestJobsListUnfinishedFirstThenFinishedNewestFirstAcrossPages(t *testing.T) {
	store := openStore(t)
	for i := range int64(6) {
		insertJob(t, store, acquiredJob("markmals/ref", i+1, t0.Add(time.Duration(i)*time.Minute)))
	}
	store.StartJob(ctx, "markmals/ref", 2, "r2", "c2", t0.Add(10*time.Minute))
	store.FinishJob(ctx, "markmals/ref", 1, "succeeded", t0.Add(30*time.Minute))
	store.FinishJob(ctx, "markmals/ref", 3, "failed", t0.Add(20*time.Minute))
	store.FinishJob(ctx, "markmals/ref", 4, "canceled", t0.Add(40*time.Minute))
	// Unfinished: 6, 5 (acquired), 2 (running), newest acquisition first; finished: 4, 1, 3.
	want := []int64{6, 5, 2, 4, 1, 3}

	var got []int64
	var after *JobCursor
	for {
		page, err := store.ListJobs(ctx, after, 2)
		if err != nil {
			t.Fatalf("ListJobs: %v", err)
		}
		for _, job := range page {
			got = append(got, job.RequestID)
		}
		if len(page) < 2 {
			break
		}
		cursor := page[len(page)-1].Cursor()
		after = &cursor
	}
	if len(got) != len(want) {
		t.Fatalf("jobs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("jobs = %v, want %v", got, want)
		}
	}
}
