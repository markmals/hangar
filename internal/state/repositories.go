package state

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/markmals/hangar/internal/actor"
)

// Enrollment is an enrolled repository's state.
type Enrollment string

const (
	// Enabled repositories get runners for their jobs.
	Enabled Enrollment = "enabled"
	// Draining repositories are taken out: their variable is gone and their
	// scale set is deleted once nothing is assigned to it.
	Draining Enrollment = "draining"
)

// Repository is an enrolled repository.
type Repository struct {
	FullName   string
	ScaleSetID int
	Enrollment Enrollment
	EnabledAt  time.Time
	// Actor last changed the enrollment.
	Actor actor.Actor
}

// PutRepository records a repository, replacing its earlier record.
func (s *Store) PutRepository(ctx context.Context, repo Repository) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO repositories (full_name, scale_set_id, enrollment, enabled_at, actor_type, actor_name)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (full_name) DO UPDATE SET
			scale_set_id = excluded.scale_set_id, enrollment = excluded.enrollment,
			enabled_at = excluded.enabled_at, actor_type = excluded.actor_type, actor_name = excluded.actor_name`,
		repo.FullName, repo.ScaleSetID, repo.Enrollment, toUnix(repo.EnabledAt), repo.Actor.Type, repo.Actor.Name)
	return err
}

// Repository returns the record of an enrolled repository.
func (s *Store) Repository(ctx context.Context, fullName string) (Repository, bool, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+repositoryColumns+` FROM repositories WHERE full_name = ?`, fullName)
	repo, err := scanRepository(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Repository{}, false, nil
	}
	return repo, err == nil, err
}

// Repositories returns every enrolled repository, sorted by full name.
func (s *Store) Repositories(ctx context.Context) ([]Repository, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+repositoryColumns+` FROM repositories ORDER BY full_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repos []Repository
	for rows.Next() {
		repo, err := scanRepository(rows)
		if err != nil {
			return nil, err
		}
		repos = append(repos, repo)
	}
	return repos, rows.Err()
}

// DeleteRepository forgets a repository.
func (s *Store) DeleteRepository(ctx context.Context, fullName string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM repositories WHERE full_name = ?`, fullName)
	return err
}

const repositoryColumns = `full_name, scale_set_id, enrollment, enabled_at, actor_type, actor_name`

type scanner interface{ Scan(dest ...any) error }

func scanRepository(row scanner) (Repository, error) {
	var repo Repository
	var enabledAt sql.NullInt64
	err := row.Scan(&repo.FullName, &repo.ScaleSetID, &repo.Enrollment, &enabledAt, &repo.Actor.Type, &repo.Actor.Name)
	repo.EnabledAt = fromUnix(enabledAt)
	return repo, err
}
