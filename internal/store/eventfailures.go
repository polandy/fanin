package store

import (
	"context"
	"database/sql"
	"fmt"
)

// BumpEventAttempt counts one more attempt to apply the event seq of project in its own committed transaction,
// before the scheduler applies it, and returns the attempts so far including this one (SCENARIOS RP-32). It sends
// no change signal: the scheduler's own write must not wake it.
func (s *Store) BumpEventAttempt(ctx context.Context, project string, seq int64) (int, error) {
	if project == "" || seq <= 0 {
		return 0, fmt.Errorf("%w: event attempt of seq %d, project %q; name the project and an event seq", ErrInvalid,
			seq, project)
	}
	var attempts int
	err := s.inTx(ctx, named("BumpEventAttempt"), func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `INSERT INTO event_failures (seq, project, attempts, last_error) VALUES (?, ?, 1, '')
			ON CONFLICT (seq) DO UPDATE SET attempts = attempts + 1 RETURNING attempts`, seq, project).Scan(&attempts)
	})
	if err != nil {
		return 0, fmt.Errorf("store: count an attempt of event %d of project %s: %w", seq, project, err)
	}
	return attempts, nil
}

// RecordEventError stores why the last attempt at event seq failed (SCENARIOS RP-32).
func (s *Store) RecordEventError(ctx context.Context, seq int64, cause string) error {
	err := s.inTx(ctx, named("RecordEventError"), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE event_failures SET last_error = ? WHERE seq = ?`, cause, seq)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: record the failure of event %d: %w", seq, err)
	}
	return nil
}

// ReleaseEventAttempt gives back one attempt counted for event seq that never ran to a verdict, as a stop or a drain
// hold leaves it (SCENARIOS RP-35). The row goes with its last attempt.
func (s *Store) ReleaseEventAttempt(ctx context.Context, seq int64) error {
	err := s.inTx(ctx, named("ReleaseEventAttempt"), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE event_failures SET attempts = attempts - 1 WHERE seq = ?`, seq); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM event_failures WHERE seq = ? AND attempts <= 0`, seq)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: release an attempt of event %d: %w", seq, err)
	}
	return nil
}

// ClearEventFailure drops the attempt count of event seq once it is applied (SCENARIOS RP-33).
func (s *Store) ClearEventFailure(ctx context.Context, seq int64) error {
	err := s.inTx(ctx, named("ClearEventFailure"), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM event_failures WHERE seq = ?`, seq)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: clear the failures of event %d: %w", seq, err)
	}
	return nil
}

// ClearEventFailure drops the attempt count of event seq inside the transaction that quarantines it.
func (t *Tx) ClearEventFailure(ctx context.Context, seq int64) error {
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM event_failures WHERE seq = ?`, seq); err != nil {
		return fmt.Errorf("store: clear the failures of event %d: %w", seq, err)
	}
	return nil
}
