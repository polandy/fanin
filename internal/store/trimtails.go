package store

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

const (
	// tailTrimMigration is the schema version after which Open trims the tails of ended runs once.
	tailTrimMigration = 63
	// tailTrimAge is how long a run must have ended for the migration to trim its tail.
	tailTrimAge = 24 * time.Hour
	// tailTrimBatch is how many runs one transaction of the migration trims.
	tailTrimBatch = 200
)

// trimEndedTails cuts the tail of every run that ended over tailTrimAge ago to model.RunTailLines lines, in batches
// of tailTrimBatch runs per transaction (SCENARIOS SQ-29).
func (s *Store) trimEndedTails(ctx context.Context) error {
	cutoff := toDB(s.clock.Now().Add(-tailTrimAge))
	var after string
	for {
		n, last, err := s.trimTailBatch(ctx, cutoff, after)
		if err != nil {
			return err
		}
		if n < tailTrimBatch {
			return nil
		}
		after = last
	}
}

// trimTailBatch trims one batch of ended runs with an id above after and returns how many it saw and the last id.
func (s *Store) trimTailBatch(ctx context.Context, cutoff int64, after string) (int, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", fmt.Errorf("store: trim run tails: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit; the trim error is the one that matters
	rows, err := tx.QueryContext(ctx, `SELECT id, tail FROM runs WHERE ended_at > 0 AND ended_at < ? AND id > ?
		AND tail <> '' ORDER BY id LIMIT ?`, cutoff, after, tailTrimBatch)
	if err != nil {
		return 0, "", fmt.Errorf("store: trim run tails: read runs: %w", err)
	}
	type row struct{ id, tail string }
	var batch []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.tail); err != nil {
			rows.Close() //nolint:errcheck // the scan error is the one that matters
			return 0, "", fmt.Errorf("store: trim run tails: scan: %w", err)
		}
		batch = append(batch, r)
	}
	if err := rows.Close(); err != nil {
		return 0, "", fmt.Errorf("store: trim run tails: read runs: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, "", fmt.Errorf("store: trim run tails: read runs: %w", err)
	}
	for _, r := range batch {
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET tail = ? WHERE id = ?`,
			model.LastLines(r.tail, model.RunTailLines), r.id); err != nil {
			return 0, "", fmt.Errorf("store: trim the tail of run %q: %w", r.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, "", fmt.Errorf("store: trim run tails: commit: %w", err)
	}
	if len(batch) == 0 {
		return 0, after, nil
	}
	return len(batch), batch[len(batch)-1].id, nil
}
