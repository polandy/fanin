package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// Run reads one run inside the transaction; a missing one is ErrNotFound.
func (t *Tx) Run(ctx context.Context, id model.RunID) (model.Run, error) {
	return readRun(ctx, t.tx, id)
}

// Runs returns the runs of a task by number inside the transaction.
func (t *Tx) Runs(ctx context.Context, task model.TaskID) ([]model.Run, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE task_id = ? ORDER BY number`,
		string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read runs of task %q: %w", task, err)
	}
	return scanAll(rows, scanRun)
}

// LatestRun reads the task's run with the highest number; a task without runs is ErrNotFound.
func (t *Tx) LatestRun(ctx context.Context, task model.TaskID) (model.Run, error) {
	r, err := scanRun(t.tx.QueryRowContext(ctx,
		`SELECT `+runColumns+` FROM runs WHERE task_id = ? ORDER BY number DESC LIMIT 1`, string(task)))
	if err != nil {
		return model.Run{}, notFound(err, "latest run of task", string(task))
	}
	return r, nil
}
