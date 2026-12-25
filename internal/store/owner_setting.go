package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// OwnerScopeGlobal is the scope of a setting for every project; any other scope is a project name.
const OwnerScopeGlobal = model.OwnerScopeGlobal

// OwnerSetting is a setting the owner changed without editing a file. The meaning of Value belongs to the package
// that owns Key.
type OwnerSetting struct {
	Scope, Key, Value string
	SetAt             time.Time
}

const ownerSettingColumns = `scope, key, value, set_at`

// SetOwnerSetting stores s, replacing an earlier value of its scope and key, stamped with the transaction time.
func (t *Tx) SetOwnerSetting(ctx context.Context, s OwnerSetting) error {
	if s.Scope == "" || s.Key == "" || s.Value == "" {
		return fmt.Errorf("%w: owner setting of scope %q key %q value %q; set all three", ErrInvalid, s.Scope, s.Key,
			s.Value)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO owner_settings (`+ownerSettingColumns+`) VALUES (?, ?, ?, ?)
		ON CONFLICT (scope, key) DO UPDATE SET value = excluded.value, set_at = excluded.set_at`, s.Scope, s.Key,
		s.Value, toDB(t.now)); err != nil {
		return fmt.Errorf("store: set the owner setting %q of scope %q: %w", s.Key, s.Scope, err)
	}
	return nil
}

// DropOwnerSetting deletes one setting; a missing one is no error.
func (t *Tx) DropOwnerSetting(ctx context.Context, scope, key string) error {
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM owner_settings WHERE scope = ? AND key = ?`, scope, key); err != nil {
		return fmt.Errorf("store: drop the owner setting %q of scope %q: %w", key, scope, err)
	}
	return nil
}

// OwnerSetting returns the setting of scope and key, and false when there is none.
func (t *Tx) OwnerSetting(ctx context.Context, scope, key string) (OwnerSetting, bool, error) {
	return ownerSetting(ctx, t.tx, scope, key)
}

// OwnerSetting returns the setting of scope and key, and false when there is none.
func (s *Store) OwnerSetting(ctx context.Context, scope, key string) (OwnerSetting, bool, error) {
	return ownerSetting(ctx, s.db, scope, key)
}

// OwnerSettings returns every setting, by scope and key.
func (s *Store) OwnerSettings(ctx context.Context) ([]OwnerSetting, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+ownerSettingColumns+` FROM owner_settings ORDER BY scope, key`)
	if err != nil {
		return nil, fmt.Errorf("store: read the owner settings: %w", err)
	}
	return scanAll(rows, scanOwnerSetting)
}

func ownerSetting(ctx context.Context, q querier, scope, key string) (OwnerSetting, bool, error) {
	o, err := scanOwnerSetting(q.QueryRowContext(ctx, `SELECT `+ownerSettingColumns+` FROM owner_settings
		WHERE scope = ? AND key = ?`, scope, key))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return OwnerSetting{}, false, nil
	case err != nil:
		return OwnerSetting{}, false, fmt.Errorf("store: read the owner setting %q of scope %q: %w", key, scope, err)
	}
	return o, true, nil
}

func scanOwnerSetting(sc scanner) (OwnerSetting, error) {
	var (
		o  OwnerSetting
		at int64
	)
	err := sc.Scan(&o.Scope, &o.Key, &o.Value, &at)
	o.SetAt = fromDB(at)
	return o, err
}
