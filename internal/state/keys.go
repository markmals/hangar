package state

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/markmals/hangar/internal/actor"
)

// Key is an SSH public key authorized to reach the service.
type Key struct {
	Name        string
	Type        string
	Fingerprint string
	Comment     string
	// Line is the key in authorized_keys format, without its comment.
	Line    string
	AddedAt time.Time
	AddedBy actor.Actor
}

// AddKey authorizes a key. Names and fingerprints are unique.
func (s *Store) AddKey(ctx context.Context, key Key) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO keys (name, type, fingerprint, comment, line, added_at, actor_type, actor_name)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		key.Name, key.Type, key.Fingerprint, key.Comment, key.Line, toUnix(key.AddedAt), key.AddedBy.Type, key.AddedBy.Name)
	return err
}

// KeyByName returns the key with the name.
func (s *Store) KeyByName(ctx context.Context, name string) (Key, bool, error) {
	return s.findKey(ctx, `name = ?`, name)
}

// KeyByFingerprint returns the key with the SHA256 fingerprint.
func (s *Store) KeyByFingerprint(ctx context.Context, fingerprint string) (Key, bool, error) {
	return s.findKey(ctx, `fingerprint = ?`, fingerprint)
}

func (s *Store) findKey(ctx context.Context, condition string, arg any) (Key, bool, error) {
	key, err := scanKey(s.db.QueryRowContext(ctx, `SELECT `+keyColumns+` FROM keys WHERE `+condition, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return Key{}, false, nil
	}
	return key, err == nil, err
}

// Keys returns up to limit keys whose names sort after afterName.
func (s *Store) Keys(ctx context.Context, afterName string, limit int) ([]Key, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+keyColumns+` FROM keys WHERE name > ? ORDER BY name LIMIT ?`,
		afterName, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []Key
	for rows.Next() {
		key, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// RemoveKey deletes the key with the name and reports whether there was one.
func (s *Store) RemoveKey(ctx context.Context, name string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM keys WHERE name = ?`, name)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

const keyColumns = `name, type, fingerprint, comment, line, added_at, actor_type, actor_name`

func scanKey(row scanner) (Key, error) {
	var key Key
	var addedAt sql.NullInt64
	err := row.Scan(&key.Name, &key.Type, &key.Fingerprint, &key.Comment, &key.Line, &addedAt,
		&key.AddedBy.Type, &key.AddedBy.Name)
	key.AddedAt = fromUnix(addedAt)
	return key, err
}
