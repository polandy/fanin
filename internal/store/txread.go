package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// Task reads one task inside the transaction.
func (t *Tx) Task(ctx context.Context, id model.TaskID) (model.Task, error) {
	return currentTask(ctx, t.tx, id)
}

// ProjectTasks reads the tasks of project inside the transaction, oldest first.
func (t *Tx) ProjectTasks(ctx context.Context, project string) ([]model.Task, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+currentColumns+` FROM tasks WHERE project = ?
		ORDER BY created_at, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read tasks of project %q: %w", project, err)
	}
	return scanAll(rows, scanCurrentTask)
}

// LastTaskEvent reads the newest event of type typ of task id inside the transaction; none is ErrNotFound.
func (t *Tx) LastTaskEvent(ctx context.Context, id model.TaskID, typ model.EventType) (model.Event, error) {
	ev, err := t.evq().one(ctx, t.tx.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.task_id = ?
		AND e.type_id = `+typeID+` ORDER BY e.seq DESC LIMIT 1`, string(id), string(typ)))
	if err != nil {
		return model.Event{}, notFound(err, "event "+string(typ)+" of task", string(id))
	}
	return ev, nil
}

// TaskEventsOfType reads every event of type typ of task id inside the transaction, in append order.
func (t *Tx) TaskEventsOfType(ctx context.Context, id model.TaskID, typ model.EventType) ([]model.Event, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.task_id = ?
		AND e.type_id = `+typeID+` ORDER BY e.seq`, string(id), string(typ))
	if err != nil {
		return nil, fmt.Errorf("store: read the %s events of task %q: %w", typ, id, err)
	}
	return t.evq().all(ctx, rows)
}

// totalChanges is the number of rows tx's connection has changed since it opened.
func totalChanges(ctx context.Context, tx *sql.Tx) (n int64, err error) {
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&n); err != nil {
		return 0, fmt.Errorf("store: read the change count: %w", err)
	}
	return n, nil
}
