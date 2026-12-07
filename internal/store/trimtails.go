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
	last, n := after, 0
	err := s.Quiet(ctx, func(ctx context.Context, tx *Tx) error {
		rows, err := tx.tx.QueryContext(ctx, `SELECT id, tail FROM runs WHERE ended_at > 0 AND ended_at < ? AND id > ?
			AND tail <> '' ORDER BY id LIMIT ?`, cutoff, after, tailTrimBatch)
		if err != nil {
			return fmt.Errorf("store: trim run tails: read runs: %w", err)
		}
		type row struct{ id, tail string }
		batch, err := scanAll(rows, func(sc scanner) (row, error) {
			var r row
			return r, sc.Scan(&r.id, &r.tail)
		})
		if err != nil {
			return fmt.Errorf("store: trim run tails: %w", err)
		}
		for _, r := range batch {
			if _, err := tx.tx.ExecContext(ctx, `UPDATE runs SET tail = ? WHERE id = ?`,
				model.LastLines(r.tail, model.RunTailLines), r.id); err != nil {
				return fmt.Errorf("store: trim the tail of run %q: %w", r.id, err)
			}
			last = r.id
		}
		n = len(batch)
		return nil
	})
	return n, last, err
}
