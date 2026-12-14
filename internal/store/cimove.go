package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// ciMoveBatch is how many legacy CI runs one transaction of the 0088 move handles.
const ciMoveBatch = 500

// ciLegacyRuns is the table migration 0088 renamed the old ci_runs to; Open empties and drops it.
const ciLegacyRuns = "ci_runs_v1"

// moveLegacyCIRuns moves every row of ci_runs_v1 into ci_heads, ci_checks and ci_runs, in transactions of
// ciMoveBatch rows that each delete what they moved, checks that ci_runs gained every row, then drops the emptied
// table (SCENARIOS CI-5). A failed batch
// keeps its rows, so the next Open goes on from there.
func (s *Store) moveLegacyCIRuns(ctx context.Context) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`,
		ciLegacyRuns).Scan(&n); err != nil {
		return fmt.Errorf("store: look for %s: %w", ciLegacyRuns, err)
	}
	if n == 0 {
		return nil
	}
	var legacy, before int
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM `+ciLegacyRuns+`), (SELECT COUNT(*) FROM ci_runs)`).
		Scan(&legacy, &before); err != nil {
		return fmt.Errorf("store: count %s and ci_runs: %w", ciLegacyRuns, err)
	}
	for {
		moved, err := s.moveCIBatch(ctx)
		if err != nil {
			return err
		}
		if moved < ciMoveBatch {
			break
		}
	}
	var left, after int
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM `+ciLegacyRuns+`), (SELECT COUNT(*) FROM ci_runs)`).
		Scan(&left, &after); err != nil {
		return fmt.Errorf("store: count %s and ci_runs: %w", ciLegacyRuns, err)
	}
	if left != 0 || after-before != legacy {
		return fmt.Errorf("%w: moving %d rows of %s left %d and added %d to ci_runs; %s is kept", ErrCorrupt, legacy,
			ciLegacyRuns, left, after-before, ciLegacyRuns)
	}
	if _, err := s.exec(ctx, "moveLegacyCIRuns", `DROP TABLE `+ciLegacyRuns); err != nil {
		return fmt.Errorf("store: drop the moved %s: %w", ciLegacyRuns, err)
	}
	return nil
}

type legacyCIRun struct {
	id                            int64
	project, task, head, check    string
	conclusion, reason, branch    string
	pr                            int
	started, finished, dur, flake int64
}

// moveCIBatch moves the oldest ciMoveBatch legacy rows and reports how many it moved.
func (s *Store) moveCIBatch(ctx context.Context) (int, error) {
	moved := 0
	err := s.Quiet(ctx, func(ctx context.Context, tx *Tx) error {
		rows, err := tx.tx.QueryContext(ctx, `SELECT id, project, task_id, pr, head, check_name, conclusion, reason,
			branch, started_at, finished_at, duration_ns, flake FROM `+ciLegacyRuns+` ORDER BY id LIMIT ?`, ciMoveBatch)
		if err != nil {
			return fmt.Errorf("store: read %s: %w", ciLegacyRuns, err)
		}
		batch, err := scanAll(rows, func(sc scanner) (legacyCIRun, error) {
			var r legacyCIRun
			return r, sc.Scan(&r.id, &r.project, &r.task, &r.pr, &r.head, &r.check, &r.conclusion, &r.reason,
				&r.branch, &r.started, &r.finished, &r.dur, &r.flake)
		})
		if err != nil {
			return fmt.Errorf("store: read %s: %w", ciLegacyRuns, err)
		}
		for _, r := range batch {
			if err := moveCIRun(ctx, tx, r); err != nil {
				return err
			}
		}
		moved = len(batch)
		return nil
	})
	return moved, err
}

func moveCIRun(ctx context.Context, tx *Tx, r legacyCIRun) error {
	concl, err := model.CIConclusionCode(model.CIConclusion(r.conclusion))
	if err != nil {
		return fmt.Errorf("store: move %s row %d: %w", ciLegacyRuns, r.id, err)
	}
	reason, err := model.CIReasonCode(model.CIReason(r.reason))
	if err != nil {
		return fmt.Errorf("store: move %s row %d: %w", ciLegacyRuns, r.id, err)
	}
	headID, err := ciHeadID(ctx, tx.tx, r.project, r.task, r.pr, r.head, r.branch)
	if err != nil {
		return err
	}
	checkID, err := ciCheckID(ctx, tx.tx, r.check)
	if err != nil {
		return err
	}
	if _, err := tx.tx.ExecContext(ctx, `INSERT INTO ci_runs (head_id, check_id, finished_at, started_at, duration_ns,
		conclusion, reason, flake) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, headID, checkID, r.finished, r.started, r.dur,
		concl, reason, r.flake); err != nil {
		return fmt.Errorf("store: move %s row %d: %w", ciLegacyRuns, r.id, err)
	}
	if _, err := tx.tx.ExecContext(ctx, `DELETE FROM `+ciLegacyRuns+` WHERE id = ?`, r.id); err != nil {
		return fmt.Errorf("store: delete moved %s row %d: %w", ciLegacyRuns, r.id, err)
	}
	return nil
}
