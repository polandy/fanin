package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

type taskShare struct {
	id    model.TaskID
	share model.RunShare
}

// attachSplit fills the run shares and size class of the tasks finished in (lo, hi] (SCENARIOS SF-62). They are read
// beside the facts, so the facts of pruned tasks keep their model split.
func (s *Store) attachSplit(ctx context.Context, tasks []model.TaskFacts, lo, hi int64) error {
	byID := make(map[model.TaskID]*model.TaskFacts, len(tasks))
	for i := range tasks {
		byID[tasks[i].TaskID] = &tasks[i]
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.task_id, r.model, r.billable_tokens, r.usd_eq FROM task_facts f
		JOIN run_facts r ON r.task_id = f.task_id WHERE f.finished_at > ? AND f.finished_at <= ?
		ORDER BY r.task_id, r.started_at, r.run_id`, lo, hi)
	if err != nil {
		return fmt.Errorf("store: read the run shares: %w", err)
	}
	shares, err := scanAll(rows, func(sc scanner) (taskShare, error) {
		var (
			r   taskShare
			usd sql.NullFloat64
		)
		err := sc.Scan(&r.id, &r.share.Model, &r.share.Tokens, &usd)
		r.share.USDEq = usdFromDB(usd)
		return r, err
	})
	if err != nil {
		return fmt.Errorf("store: read the run shares: %w", err)
	}
	for _, r := range shares {
		if f := byID[r.id]; f != nil {
			f.RunShares = append(f.RunShares, r.share)
		}
	}
	rows, err = s.db.QueryContext(ctx, `SELECT t.id, t.size FROM task_facts f JOIN tasks t ON t.id = f.task_id
		WHERE f.finished_at > ? AND f.finished_at <= ?`, lo, hi)
	if err != nil {
		return fmt.Errorf("store: read the task sizes: %w", err)
	}
	sizes, err := scanAll(rows, func(sc scanner) (r struct {
		id   model.TaskID
		size model.Size
	}, err error) {
		err = sc.Scan(&r.id, &r.size)
		return r, err
	})
	if err != nil {
		return fmt.Errorf("store: read the task sizes: %w", err)
	}
	for _, r := range sizes {
		if f := byID[r.id]; f != nil {
			// An unset size weighs as M (MS-12).
			f.Size = cmp.Or(r.size, model.SizeM)
		}
	}
	return nil
}
