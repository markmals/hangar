package state

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// JobState is where a job is in its life on the pool.
type JobState string

const (
	JobAcquired JobState = "acquired"
	JobRunning  JobState = "running"
	JobFinished JobState = "finished"
)

// ResultInterrupted is the result of a job the service stopped tracking
// because it restarted while the job was unfinished.
const ResultInterrupted = "interrupted"

// Job is a job GitHub assigned to one of the pool's scale sets. Its JobID
// identifies it; GitHub sends no request ID (RequestID 0) for a job it
// assigns without offering it first.
type Job struct {
	ID          int64
	Repository  string
	RequestID   int64
	JobID       string
	Workflow    string
	WorkflowRef string
	Name        string
	RunID       int64
	Runner      string
	Container   string
	State       JobState
	Result      string
	AcquiredAt  time.Time
	StartedAt   time.Time
	FinishedAt  time.Time
}

// JobCursor is a position in ListJobs' order: unfinished jobs first, newest
// acquisition first, then finished jobs, newest finish first.
type JobCursor struct {
	Finished bool
	At       time.Time
	ID       int64
}

// Cursor is the position just after the job.
func (j Job) Cursor() JobCursor {
	if j.State == JobFinished {
		return JobCursor{Finished: true, At: j.FinishedAt, ID: j.ID}
	}
	return JobCursor{At: j.AcquiredAt, ID: j.ID}
}

// InsertJob records an assigned job and returns its ID. A repository's job IDs
// are unique.
func (s *Store) InsertJob(ctx context.Context, job Job) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs (repository, request_id, job_id, workflow, workflow_ref, name, run_id, state, acquired_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'acquired', ?)`,
		job.Repository, job.RequestID, job.JobID, job.Workflow, job.WorkflowRef, job.Name, job.RunID, toUnix(job.AcquiredAt))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// Job returns the repository's job with the job ID.
func (s *Store) Job(ctx context.Context, repository, jobID string) (Job, bool, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE repository = ? AND job_id = ?`,
		repository, jobID)
	job, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, false, nil
	}
	return job, err == nil, err
}

// StartJob records that an acquired job started on a runner. A job that
// already started or finished is left as it is.
func (s *Store) StartJob(ctx context.Context, repository, jobID, runner, container string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET state = 'running', runner = ?, container = ?, started_at = ?
		WHERE repository = ? AND job_id = ? AND state = 'acquired'`,
		runner, container, toUnix(at), repository, jobID)
	return err
}

// FinishJob records an unfinished job's result. A finished job keeps its
// first result.
func (s *Store) FinishJob(ctx context.Context, repository, jobID, result string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET state = 'finished', result = ?, finished_at = ?
		WHERE repository = ? AND job_id = ? AND state != 'finished'`,
		result, toUnix(at), repository, jobID)
	return err
}

// InterruptUnfinished finishes every unfinished job with ResultInterrupted and
// returns how many there were.
func (s *Store) InterruptUnfinished(ctx context.Context, at time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET state = 'finished', result = ?, finished_at = ? WHERE state != 'finished'`,
		ResultInterrupted, toUnix(at))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ListJobs returns up to limit jobs after the cursor (from the start when it
// is nil) in JobCursor's order.
func (s *Store) ListJobs(ctx context.Context, after *JobCursor, limit int) ([]Job, error) {
	const order = `(state = 'finished')`
	const at = `(CASE WHEN state = 'finished' THEN finished_at ELSE acquired_at END)`
	query := `SELECT ` + jobColumns + ` FROM jobs`
	var args []any
	if after != nil {
		query += ` WHERE ` + order + ` > ? OR (` + order + ` = ? AND (` + at + ` < ? OR (` + at + ` = ? AND id < ?)))`
		finished := after.Finished
		position := toUnix(after.At)
		args = append(args, finished, finished, position, position, after.ID)
	}
	query += ` ORDER BY ` + order + `, ` + at + ` DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

const jobColumns = `id, repository, request_id, job_id, workflow, workflow_ref, name, run_id, runner, container,
	state, result, acquired_at, started_at, finished_at`

func scanJob(row scanner) (Job, error) {
	var job Job
	var acquiredAt, startedAt, finishedAt sql.NullInt64
	err := row.Scan(&job.ID, &job.Repository, &job.RequestID, &job.JobID, &job.Workflow, &job.WorkflowRef, &job.Name,
		&job.RunID, &job.Runner, &job.Container, &job.State, &job.Result, &acquiredAt, &startedAt, &finishedAt)
	job.AcquiredAt, job.StartedAt, job.FinishedAt = fromUnix(acquiredAt), fromUnix(startedAt), fromUnix(finishedAt)
	return job, err
}
