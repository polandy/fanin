package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

const (
	// hintDedupMigration is the schema version after which Open empties the run hints equal to their task's prompt.
	hintDedupMigration = 86
	// hintDedupBatch is how many runs one transaction of the migration reads.
	hintDedupBatch = 200
)

// dedupRunHints empties every run hint that equals its task's prompt, in batches of hintDedupBatch runs per
// transaction (SCENARIOS SQ-40).
func (s *Store) dedupRunHints(ctx context.Context) error {
	var after string
	for {
		n, last, err := s.dedupHintBatch(ctx, after)
		if err != nil {
			return err
		}
		if n < hintDedupBatch {
			return nil
		}
		after = last
	}
}

// dedupHintBatch handles one batch of runs with a hint and an id above after; it returns how many it saw and the last id.
func (s *Store) dedupHintBatch(ctx context.Context, after string) (int, string, error) {
	last, n := after, 0
	err := s.Quiet(ctx, func(ctx context.Context, tx *Tx) error {
		rows, err := tx.tx.QueryContext(ctx, `SELECT runs.id, runs.hint, tasks.prompt FROM runs JOIN tasks ON tasks.id = runs.task_id
			WHERE runs.hint <> '' AND runs.id > ? ORDER BY runs.id LIMIT ?`, after, hintDedupBatch)
		if err != nil {
			return fmt.Errorf("store: dedup run hints: read runs: %w", err)
		}
		type row struct{ id, hint, prompt string }
		batch, err := scanAll(rows, func(sc scanner) (row, error) {
			var r row
			return r, sc.Scan(&r.id, &r.hint, &r.prompt)
		})
		if err != nil {
			return fmt.Errorf("store: dedup run hints: %w", err)
		}
		for _, r := range batch {
			last = r.id
			if _, same := model.StoredHint(r.hint, r.prompt); !same {
				continue
			}
			if _, err := tx.tx.ExecContext(ctx, `UPDATE runs SET hint = '', hint_is_prompt = 1 WHERE id = ?`, r.id); err != nil {
				return fmt.Errorf("store: empty the hint of run %q: %w", r.id, err)
			}
		}
		n = len(batch)
		return nil
	})
	return n, last, err
}
