package sched

import (
	"cmp"
	"context"
	"slices"

	"github.com/polandy/fanin/internal/store"
)

// inFiringOrder sorts timers by due time, then by arming time, project, task and kind, never by their random ID.
func inFiringOrder(timers []store.Timer) []store.Timer {
	slices.SortStableFunc(timers, func(a, b store.Timer) int {
		return cmp.Or(a.DueAt.Compare(b.DueAt), a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Project, b.Project),
			cmp.Compare(a.TaskID, b.TaskID), cmp.Compare(a.Kind, b.Kind))
	})
	return timers
}

// disarm disarms each of timers in tx.
func disarm(ctx context.Context, tx *store.Tx, timers []store.Timer) error {
	for _, t := range timers {
		if err := tx.DisarmTimer(ctx, t.ID); err != nil {
			return err
		}
	}
	return nil
}
