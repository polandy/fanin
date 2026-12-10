package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// Task reads one task inside the transaction.
func (t *Tx) Task(ctx context.Context, id model.TaskID) (model.Task, error) {
	return readTask(ctx, t.tx, id)
}

// ProjectTasks reads the tasks of project inside the transaction, oldest first.
func (t *Tx) ProjectTasks(ctx context.Context, project string) ([]model.Task, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE project = ?
		ORDER BY created_at, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read tasks of project %q: %w", project, err)
	}
	return scanAll(rows, scanTask)
}

// LastTaskEvent reads the newest event of type typ of task id inside the transaction; none is ErrNotFound.
func (t *Tx) LastTaskEvent(ctx context.Context, id model.TaskID, typ model.EventType) (model.Event, error) {
	ev, err := scanEvent(t.tx.QueryRowContext(ctx, `SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor,
		attrs FROM events WHERE task_id = ? AND type = ? ORDER BY seq DESC LIMIT 1`, string(id), string(typ)))
	if err != nil {
		return model.Event{}, notFound(err, "event "+string(typ)+" of task", string(id))
	}
	return ev, nil
}
