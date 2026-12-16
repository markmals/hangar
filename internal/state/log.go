package state

import (
	"context"
	"database/sql"
	"time"

	"github.com/markmals/hangar/internal/actor"
)

// Change is one change the service made, in its audit log.
type Change struct {
	At     time.Time
	Actor  actor.Actor
	Action string
	Target string
	Detail string
}

// RecordChange appends a change to the audit log.
func (s *Store) RecordChange(ctx context.Context, change Change) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO changes (at, actor_type, actor_name, action, target, detail) VALUES (?, ?, ?, ?, ?, ?)`,
		toUnix(change.At), change.Actor.Type, change.Actor.Name, change.Action, change.Target, change.Detail)
	return err
}

// Changes returns the audit log, oldest first.
func (s *Store) Changes(ctx context.Context) ([]Change, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, actor_type, actor_name, action, target, detail FROM changes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []Change
	for rows.Next() {
		var change Change
		var at sql.NullInt64
		if err := rows.Scan(&at, &change.Actor.Type, &change.Actor.Name, &change.Action, &change.Target, &change.Detail); err != nil {
			return nil, err
		}
		change.At = fromUnix(at)
		changes = append(changes, change)
	}
	return changes, rows.Err()
}

// EventKind classifies an event service status shows.
type EventKind string

const (
	EventError   EventKind = "error"
	EventPrivacy EventKind = "privacy"
	EventImage   EventKind = "image"
)

// Event is something an operator should see in service status: an error, a
// privacy refusal or an image build.
type Event struct {
	At   time.Time
	Kind EventKind
	// Repository is empty for an event about no repository.
	Repository string
	Message    string
}

// RecordEvent appends an event.
func (s *Store) RecordEvent(ctx context.Context, event Event) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO events (at, kind, repository, message) VALUES (?, ?, ?, ?)`,
		toUnix(event.At), event.Kind, event.Repository, event.Message)
	return err
}

// RecentEvents returns the newest limit events, newest first.
func (s *Store) RecentEvents(ctx context.Context, limit int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, kind, repository, message FROM events ORDER BY at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var event Event
		var at sql.NullInt64
		if err := rows.Scan(&at, &event.Kind, &event.Repository, &event.Message); err != nil {
			return nil, err
		}
		event.At = fromUnix(at)
		events = append(events, event)
	}
	return events, rows.Err()
}
