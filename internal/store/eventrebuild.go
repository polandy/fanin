package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// EventRebuildBatch is how many events of the old table one transaction of the lean-row rebuild copies (SCENARIOS
// SQ-46).
const EventRebuildBatch = 5000

// rebuildBatchSQL reads the highest seq of the next batch above the watermark.
const rebuildBatchSQL = `SELECT MAX(seq) FROM (SELECT seq FROM events_old WHERE seq > ? ORDER BY seq LIMIT ?)`

// eventRebuildPending reports whether migration 0103 left events_old to copy.
func eventRebuildPending(ctx context.Context, q querier) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'events_old'`).Scan(&n); err != nil {
		return false, fmt.Errorf("store: read whether the event rebuild is pending: %w", err)
	}
	return n > 0, nil
}

// rebuildEvents copies events_old into the lean events table, one transaction per batch above the stored
// watermark, so an interrupted open resumes where it stopped. It keeps every seq, drops the old table and then runs
// the storage maintenance pass until it reclaims no more pages (SCENARIOS SQ-46).
func (s *Store) rebuildEvents(ctx context.Context) error {
	pending, err := eventRebuildPending(ctx, s.db)
	if err != nil || !pending {
		return err
	}
	for {
		done, err := s.rebuildBatch(ctx)
		if err != nil {
			return err
		}
		if done {
			break
		}
	}
	if err := s.dropOldEvents(ctx); err != nil {
		return err
	}
	for {
		m, err := s.Maintain(ctx)
		if err != nil {
			return fmt.Errorf("store: reclaim the pages of the old event table: %w", err)
		}
		if m.PagesFreed == 0 {
			s.log.InfoContext(ctx, "store: rebuilt the event rows", "freelist", m.Freelist, "auto_vacuum", m.AutoVacuum)
			return nil
		}
	}
}

// rebuildBatch copies the next batch above the watermark and moves the watermark in one transaction; done is set
// when nothing is left to copy.
func (s *Store) rebuildBatch(ctx context.Context) (done bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: begin an event rebuild batch: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	var lo int64
	if err := tx.QueryRowContext(ctx, `SELECT done_seq FROM event_rebuild WHERE id = 1`).Scan(&lo); err != nil {
		return false, fmt.Errorf("store: read the event rebuild watermark: %w", err)
	}
	var hi sql.NullInt64
	if err := tx.QueryRowContext(ctx, rebuildBatchSQL, lo, EventRebuildBatch).Scan(&hi); err != nil {
		return false, fmt.Errorf("store: read the event rebuild batch above %d: %w", lo, err)
	}
	if !hi.Valid {
		return true, tx.Rollback()
	}
	for _, step := range []struct{ what, sql string }{
		{"the event types", `INSERT OR IGNORE INTO event_types (name) SELECT DISTINCT type FROM events_old
			WHERE seq > ?1 AND seq <= ?2`},
		{"the projects", `INSERT OR IGNORE INTO projects (name) SELECT DISTINCT project FROM events_old
			WHERE seq > ?1 AND seq <= ?2`},
		{"the events", `INSERT INTO events (seq, type_id, project_id, task_id, run_no, at, detail, from_state, to_state,
			actor, attrs) SELECT o.seq, t.id, p.id, o.task_id, CASE WHEN o.run_id = '' THEN 0 ELSE COALESCE(
			(SELECT r.number FROM runs r WHERE r.id = o.run_id AND r.task_id = o.task_id AND r.number > 0), -1) END,
			o.at, o.detail, o.from_state, o.to_state, o.actor, o.attrs FROM events_old o
			JOIN event_types t ON t.name = o.type JOIN projects p ON p.name = o.project
			WHERE o.seq > ?1 AND o.seq <= ?2 ORDER BY o.seq`},
		{"the run ids", `INSERT INTO event_run_ids (seq, run_id) SELECT o.seq, o.run_id FROM events_old o
			JOIN events e ON e.seq = o.seq WHERE o.seq > ?1 AND o.seq <= ?2 AND e.run_no < 0`},
		{"the newest event per project", `INSERT INTO project_latest (project_id, seq) SELECT project_id, MAX(seq)
			FROM events WHERE seq > ?1 AND seq <= ?2 GROUP BY project_id
			ON CONFLICT (project_id) DO UPDATE SET seq = MAX(seq, excluded.seq)`},
		{"the watermark", `UPDATE event_rebuild SET done_seq = ?2 WHERE id = 1 AND done_seq = ?1`},
	} {
		if _, err := tx.ExecContext(ctx, step.sql, lo, hi.Int64); err != nil {
			return false, fmt.Errorf("store: rebuild %s of events %d to %d: %w", step.what, lo+1, hi.Int64, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: commit the event rebuild batch to %d: %w", hi.Int64, err)
	}
	return false, nil
}

// dropOldEvents drops the copied old table and the watermark in one transaction, after checking every row moved.
func (s *Store) dropOldEvents(ctx context.Context) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin dropping the old event table: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	var missing int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM events_old o
		WHERE NOT EXISTS (SELECT 1 FROM events e WHERE e.seq = o.seq)`).Scan(&missing); err != nil {
		return fmt.Errorf("store: check the event rebuild: %w", err)
	}
	if missing > 0 {
		return fmt.Errorf("%w: %d events of events_old are missing from events after the rebuild; restore the "+
			"pre-migration backup", ErrMigration, missing)
	}
	for _, q := range []string{`DROP TABLE events_old`, `DROP TABLE event_rebuild`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("store: finish the event rebuild (%s): %w", q, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit the end of the event rebuild: %w", err)
	}
	return nil
}
