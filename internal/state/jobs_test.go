package state

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// assignedJob is a job as GitHub assigns it straight to a scale set: with no
// runner request ID.
func assignedJob(repository, jobID string, at time.Time) Job {
	return Job{
		Repository:  repository,
		JobID:       jobID,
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

func TestJobIDIsUniquePerRepositoryAndRequestIDsMayRepeat(t *testing.T) {
	store := openStore(t)
	insertJob(t, store, assignedJob("markmals/ref", "job-a", t0))
	insertJob(t, store, assignedJob("markmals/ref", "job-b", t0))
	if _, err := store.InsertJob(ctx, assignedJob("markmals/ref", "job-a", t0)); err == nil {
		t.Fatal("a second job with the same job ID in the same repository was inserted")
	}
	insertJob(t, store, assignedJob("markmals/trove", "job-a", t0))
}

func TestJobMovesFromAcquiredToRunningToFinished(t *testing.T) {
	store := openStore(t)
	insertJob(t, store, assignedJob("markmals/ref", "job-a", t0))
	insertJob(t, store, assignedJob("markmals/ref", "job-b", t0))

	if err := store.StartJob(ctx, "markmals/ref", "job-a", "tangerine-0a1b2c3d", "c1", t0.Add(time.Minute)); err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	if err := store.FinishJob(ctx, "markmals/ref", "job-a", "succeeded", t0.Add(3*time.Minute)); err != nil {
		t.Fatalf("FinishJob: %v", err)
	}
	// A redelivered JobStarted must not reopen a finished job.
	if err := store.StartJob(ctx, "markmals/ref", "job-a", "tangerine-ffffffff", "c2", t0.Add(4*time.Minute)); err != nil {
		t.Fatalf("StartJob again: %v", err)
	}
	if err := store.FinishJob(ctx, "markmals/ref", "job-a", "failed", t0.Add(5*time.Minute)); err != nil {
		t.Fatalf("FinishJob again: %v", err)
	}

	job, found, err := store.Job(ctx, "markmals/ref", "job-a")
	if err != nil || !found {
		t.Fatalf("Job = %v, %v", found, err)
	}
	if job.State != JobFinished || job.Result != "succeeded" || job.Runner != "tangerine-0a1b2c3d" || job.Container != "c1" {
		t.Fatalf("job = %+v", job)
	}
	if !job.StartedAt.Equal(t0.Add(time.Minute)) || !job.FinishedAt.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("job times = %v, %v", job.StartedAt, job.FinishedAt)
	}
	if other, _, _ := store.Job(ctx, "markmals/ref", "job-b"); other.State != JobAcquired {
		t.Fatalf("the other job = %+v", other)
	}
}

func TestInterruptUnfinishedFinishesOnlyUnfinishedJobs(t *testing.T) {
	store := openStore(t)
	for _, jobID := range []string{"job-1", "job-2", "job-3"} {
		insertJob(t, store, assignedJob("markmals/ref", jobID, t0))
	}
	store.StartJob(ctx, "markmals/ref", "job-2", "tangerine-00000002", "c2", t0)
	store.FinishJob(ctx, "markmals/ref", "job-3", "succeeded", t0)

	count, err := store.InterruptUnfinished(ctx, t0.Add(time.Hour))
	if err != nil || count != 2 {
		t.Fatalf("InterruptUnfinished = %d, %v", count, err)
	}
	for jobID, result := range map[string]string{"job-1": "interrupted", "job-2": "interrupted", "job-3": "succeeded"} {
		job, _, _ := store.Job(ctx, "markmals/ref", jobID)
		if job.State != JobFinished || job.Result != result {
			t.Fatalf("job %s = %s/%s, want finished/%s", jobID, job.State, job.Result, result)
		}
	}
}

func TestJobsListUnfinishedFirstThenFinishedNewestFirstAcrossPages(t *testing.T) {
	store := openStore(t)
	for i := range 6 {
		insertJob(t, store, assignedJob("markmals/ref", string(rune('1'+i)), t0.Add(time.Duration(i)*time.Minute)))
	}
	store.StartJob(ctx, "markmals/ref", "2", "r2", "c2", t0.Add(10*time.Minute))
	store.FinishJob(ctx, "markmals/ref", "1", "succeeded", t0.Add(30*time.Minute))
	store.FinishJob(ctx, "markmals/ref", "3", "failed", t0.Add(20*time.Minute))
	store.FinishJob(ctx, "markmals/ref", "4", "canceled", t0.Add(40*time.Minute))
	// Unfinished: 6, 5 (acquired), 2 (running), newest acquisition first; finished: 4, 1, 3.
	want := "652413"

	var got string
	var after *JobCursor
	for {
		page, err := store.ListJobs(ctx, after, 2)
		if err != nil {
			t.Fatalf("ListJobs: %v", err)
		}
		for _, job := range page {
			got += job.JobID
		}
		if len(page) < 2 {
			break
		}
		cursor := page[len(page)-1].Cursor()
		after = &cursor
	}
	if got != want {
		t.Fatalf("jobs = %s, want %s", got, want)
	}
}

// A version-1 database, as the first release left it, keyed jobs by request
// ID. GitHub sends request ID 0 for every job it assigns without an offer, so
// such a database may hold one job under two rows.
func TestOpeningAVersionOneDatabaseKeysItsJobsByJobIDAndKeepsThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hangar.sqlite3")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, statement := range []string{
		migrations[0],
		`PRAGMA user_version = 1`,
		`INSERT INTO jobs (id, repository, request_id, job_id, workflow, workflow_ref, name, run_id, runner, state, result, acquired_at, finished_at)
		 VALUES (1, 'markmals/ref', 0, 'job-a', 'CI', 'ref', 'Check', 2025, 'tangerine-0000000a', 'finished', 'succeeded', 10, 20),
		        (2, 'markmals/ref', 7, 'job-b', 'CI', 'ref', 'Lint', 2025, '', 'acquired', '', 30, NULL),
		        (3, 'markmals/ref', 9, 'job-a', 'CI', 'ref', 'Check', 2025, '', 'acquired', '', 40, NULL)`,
	} {
		if _, err := old.Exec(statement); err != nil {
			t.Fatalf("build a version-1 database: %v", err)
		}
	}
	old.Close()

	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	first, found, err := store.Job(ctx, "markmals/ref", "job-a")
	if err != nil || !found || first.ID != 1 || first.Result != "succeeded" || first.Runner != "tangerine-0000000a" {
		t.Fatalf("job-a = %+v, %v, %v; want the first row recorded for it", first, found, err)
	}
	if second, found, _ := store.Job(ctx, "markmals/ref", "job-b"); !found || second.ID != 2 || second.RequestID != 7 {
		t.Fatalf("job-b = %+v, %v", second, found)
	}
	jobs, err := store.ListJobs(ctx, nil, 10)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
	insertJob(t, store, assignedJob("markmals/ref", "job-c", t0))
	if _, err := store.InsertJob(ctx, assignedJob("markmals/ref", "job-b", t0)); err == nil {
		t.Fatal("a second row for job-b was inserted after the migration")
	}
}
