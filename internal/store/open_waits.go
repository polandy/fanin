package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// OpenWaits reads the waits of every task of every project that is not in a final state, and the replacement of every
// superseded task, live or archived. A wait list that cannot be read is ErrCorrupt (SCENARIOS XP-22b to XP-22d).
func (t *Tx) OpenWaits(ctx context.Context) (model.WaitGraph, error) {
	g := model.WaitGraph{Waits: map[model.TaskID][]model.TaskID{}, Replaced: map[model.TaskID]model.TaskID{}}
	if err := t.readWaits(ctx, g.Waits); err != nil {
		return model.WaitGraph{}, fmt.Errorf("store: read the open waits: %w", err)
	}
	if err := t.readReplaced(ctx, g.Replaced); err != nil {
		return model.WaitGraph{}, fmt.Errorf("store: read the replacements of the open waits: %w", err)
	}
	return g, nil
}

func (t *Tx) readWaits(ctx context.Context, into map[model.TaskID][]model.TaskID) error {
	var final []any
	for _, st := range model.AllTaskStates {
		if st.Terminal() {
			final = append(final, string(st))
		}
	}
	return t.eachPair(ctx, func(id, raw string) error {
		after, _, err := decodeAfter(raw)
		if err != nil {
			return corrupt("after_ids of task", id, err)
		}
		into[model.TaskID(id)] = after
		return nil
	}, `SELECT id, after_ids FROM tasks WHERE after_ids != '[]'
		AND state NOT IN (`+placeholders(1, len(final))+`)`, final...)
}

// readReplaced reads superseded_by where model.Task.Superseded holds: a retried task stands for itself.
func (t *Tx) readReplaced(ctx context.Context, into map[model.TaskID]model.TaskID) error {
	return t.eachPair(ctx, func(id, by string) error {
		into[model.TaskID(id)] = model.TaskID(by)
		return nil
	}, `SELECT id, superseded_by FROM tasks WHERE superseded_by != '' AND state IN (?1, ?2)
		UNION ALL SELECT id, superseded_by FROM task_tombstones WHERE superseded_by != '' AND state IN (?1, ?2)`,
		string(model.TaskFailed), string(model.TaskCanceled))
}

// eachPair calls fn with the two text columns of every row of query.
func (t *Tx) eachPair(ctx context.Context, fn func(a, b string) error, query string, args ...any) error {
	rows, err := t.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	_, err = scanAll(rows, func(sc scanner) (struct{}, error) {
		var a, b string
		if err := sc.Scan(&a, &b); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, fn(a, b)
	})
	return err
}
