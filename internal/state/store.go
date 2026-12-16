// Package state is the service's SQLite database: enrolled repositories, job
// history, authorized SSH keys, the audit log of changes and recent events.
// The service is its only writer. Nothing in it is a credential.
package state

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "github.com/glebarez/go-sqlite"
)

// Store is an open state database.
type Store struct {
	db *sql.DB
}

// Open opens the database at path, creating it when it does not exist, and
// brings its schema up to date.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open state %s: %w", path, err)
	}
	// One connection serializes every statement; the service's load is a few
	// writes a minute, and SQLite allows only one writer anyway.
	db.SetMaxOpenConns(1)
	if err := migrate(context.Background(), db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open state %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

var migrations = []string{
	`CREATE TABLE repositories (
		full_name    TEXT PRIMARY KEY,
		scale_set_id INTEGER NOT NULL,
		enrollment   TEXT NOT NULL CHECK (enrollment IN ('enabled', 'draining')),
		enabled_at   INTEGER NOT NULL,
		actor_type   TEXT NOT NULL,
		actor_name   TEXT NOT NULL
	);
	CREATE TABLE jobs (
		id           INTEGER PRIMARY KEY,
		repository   TEXT NOT NULL,
		request_id   INTEGER NOT NULL,
		job_id       TEXT NOT NULL,
		workflow     TEXT NOT NULL,
		workflow_ref TEXT NOT NULL,
		name         TEXT NOT NULL,
		run_id       INTEGER NOT NULL,
		runner       TEXT NOT NULL DEFAULT '',
		container    TEXT NOT NULL DEFAULT '',
		state        TEXT NOT NULL CHECK (state IN ('acquired', 'running', 'finished')),
		result       TEXT NOT NULL DEFAULT '',
		acquired_at  INTEGER NOT NULL,
		started_at   INTEGER,
		finished_at  INTEGER,
		UNIQUE (repository, request_id)
	);
	CREATE TABLE keys (
		name        TEXT PRIMARY KEY,
		type        TEXT NOT NULL,
		fingerprint TEXT NOT NULL UNIQUE,
		comment     TEXT NOT NULL,
		line        TEXT NOT NULL,
		added_at    INTEGER NOT NULL,
		actor_type  TEXT NOT NULL,
		actor_name  TEXT NOT NULL
	);
	CREATE TABLE changes (
		id         INTEGER PRIMARY KEY,
		at         INTEGER NOT NULL,
		actor_type TEXT NOT NULL,
		actor_name TEXT NOT NULL,
		action     TEXT NOT NULL,
		target     TEXT NOT NULL,
		detail     TEXT NOT NULL
	);
	CREATE TABLE events (
		id         INTEGER PRIMARY KEY,
		at         INTEGER NOT NULL,
		kind       TEXT NOT NULL CHECK (kind IN ('error', 'privacy', 'image')),
		repository TEXT NOT NULL,
		message    TEXT NOT NULL
	);`,
	// Jobs are keyed by job ID: GitHub sends request ID 0 for every job it
	// assigns without an offer. A job recorded under two request IDs keeps its
	// first row.
	`CREATE TABLE jobs_by_job_id (
		id           INTEGER PRIMARY KEY,
		repository   TEXT NOT NULL,
		request_id   INTEGER NOT NULL,
		job_id       TEXT NOT NULL,
		workflow     TEXT NOT NULL,
		workflow_ref TEXT NOT NULL,
		name         TEXT NOT NULL,
		run_id       INTEGER NOT NULL,
		runner       TEXT NOT NULL DEFAULT '',
		container    TEXT NOT NULL DEFAULT '',
		state        TEXT NOT NULL CHECK (state IN ('acquired', 'running', 'finished')),
		result       TEXT NOT NULL DEFAULT '',
		acquired_at  INTEGER NOT NULL,
		started_at   INTEGER,
		finished_at  INTEGER,
		UNIQUE (repository, job_id)
	);
	INSERT INTO jobs_by_job_id
		SELECT * FROM jobs WHERE id IN (SELECT MIN(id) FROM jobs GROUP BY repository, job_id);
	DROP TABLE jobs;
	ALTER TABLE jobs_by_job_id RENAME TO jobs;`,
}

// migrate applies every migration newer than the database's user_version, each
// in its own transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	for next := version; next < len(migrations); next++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[next]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate schema to version %d: %w", next+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, next+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Times are stored as Unix nanoseconds, so they sort as numbers; a zero time is
// NULL.
func toUnix(t time.Time) sql.NullInt64 {
	if t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.UnixNano(), Valid: true}
}

func fromUnix(n sql.NullInt64) time.Time {
	if !n.Valid {
		return time.Time{}
	}
	return time.Unix(0, n.Int64).UTC()
}
