package store

import (
	"context"
	"database/sql"
	"fmt"
)

// SetEventCursor stores the scheduler's event cursor of project: every event up to seq is applied or skipped
// (see SCENARIOS FP-10). It appends no event.
func (t *Tx) SetEventCursor(ctx context.Context, project string, seq int64) error {
	if project == "" || seq < 0 {
		return fmt.Errorf("%w: event cursor %d of project %q; name the project and count from 0", ErrInvalid, seq,
			project)
	}
	_, err := t.tx.ExecContext(ctx, `INSERT INTO event_cursors (project, seq) VALUES (?, ?)
		ON CONFLICT (project) DO UPDATE SET seq = excluded.seq`, project, seq)
	if err != nil {
		return fmt.Errorf("store: write the event cursor of project %s: %w", project, err)
	}
	return nil
}

// SaveEventCursors stores the cursors in one transaction without a change signal: a cursor moves no state a
// reader of Changed waits on, and the signal would wake the scheduler for its own write (SCENARIOS FP-10).
func (s *Store) SaveEventCursors(ctx context.Context, cursors map[string]int64) error {
	return s.inTx(ctx, named("SaveEventCursors"), nil, func(tx *sql.Tx) error {
		t := &Tx{tx: tx, now: s.clock.Now(), names: s.names}
		for project, seq := range cursors {
			if err := t.SetEventCursor(ctx, project, seq); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM event_failures WHERE project = ? AND seq <= ?`, project, seq); err != nil {
				return fmt.Errorf("store: drop the failure counts of project %s up to event %d: %w", project, seq, err)
			}
		}
		return nil
	})
}

// EventCursors returns the stored event cursor of every project; a project without one is missing.
func (s *Store) EventCursors(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, seq FROM event_cursors`)
	if err != nil {
		return nil, fmt.Errorf("store: read the event cursors: %w", err)
	}
	type cursor struct {
		project string
		seq     int64
	}
	all, err := scanAll(rows, func(r scanner) (cursor, error) {
		var c cursor
		return c, r.Scan(&c.project, &c.seq)
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the event cursors: %w", err)
	}
	out := make(map[string]int64, len(all))
	for _, c := range all {
		out[c.project] = c.seq
	}
	return out, nil
}
