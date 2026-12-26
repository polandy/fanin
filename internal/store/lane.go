package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// currentColumns are taskColumns plus the columns only the current schema has, which every task read outside a write
// adds; readTask leaves them out, so a store at an older schema still writes tasks (SCENARIOS CH-64, LD-14, SF-100).
const currentColumns = taskColumns + `, lane, host, found_by`

// scanCurrentTask scans a row of currentColumns.
func scanCurrentTask(sc scanner) (model.Task, error) {
	var lane, host, foundBy string
	t, err := scanTask(moreScanner{sc: sc, more: []any{&lane, &host, &foundBy}})
	if err != nil {
		return t, err
	}
	t.Lane, t.Host = lane, host
	if t.FoundBy, err = model.ParseFoundBy(foundBy); err != nil {
		return model.Task{}, corrupt("task", string(t.ID), err)
	}
	return t, nil
}

// moreScanner scans more after the task columns.
type moreScanner struct {
	sc   scanner
	more []any
}

// Scan scans dest, then the further columns.
func (m moreScanner) Scan(dest ...any) error { return m.sc.Scan(append(dest, m.more...)...) }

// createFoundBy writes the finder of a task just created, apart from the insert like its lane; the row stays at its
// first revision (SCENARIOS SF-100).
func (t *Tx) createFoundBy(ctx context.Context, task model.Task) error {
	if task.FoundBy == "" {
		return nil
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET found_by = ? WHERE id = ?`, string(task.FoundBy),
		string(task.ID)); err != nil {
		return fmt.Errorf("store: set found_by of task %q: %w", task.ID, err)
	}
	return nil
}

// createLane writes the lane of a task just created, apart from the insert, so a store at an older schema still
// creates tasks without one (SCENARIOS CH-64).
func (t *Tx) createLane(ctx context.Context, task model.Task) error {
	if task.Lane == "" {
		return nil
	}
	return t.SetTaskLane(ctx, task.ID, task.Lane)
}
