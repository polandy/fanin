package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// RecordQueueWait stores kind as the wait kind of the queued task id and appends its queue_waiting event, both only
// when the kind differs from the stored one. It reports whether it recorded (SCENARIOS SF-31).
func (t *Tx) RecordQueueWait(ctx context.Context, project string, id model.TaskID, kind model.WaitKind,
	detail string) (bool, error) {
	res, err := t.tx.ExecContext(ctx, `INSERT INTO queue_wait (task_id, project, kind, detail) VALUES (?, ?, ?, ?)
		ON CONFLICT (task_id) DO UPDATE SET project = excluded.project, kind = excluded.kind, detail = excluded.detail
		WHERE queue_wait.kind <> excluded.kind`, string(id), project, string(kind), detail)
	if err != nil {
		return false, fmt.Errorf("store: record the wait kind %s of task %q: %w", kind, id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: record the wait kind %s of task %q: %w", kind, id, err)
	}
	if n == 0 {
		return false, nil
	}
	_, err = t.AppendEvent(ctx, model.Event{Project: project, TaskID: id, Type: model.EventQueueWaiting, Detail: detail,
		Attrs: map[string]string{model.AttrKind: string(kind)}})
	return err == nil, err
}

// PruneQueueWaits deletes the wait kinds of project's tasks that are no longer queued; it writes only when one is stale.
func (s *Store) PruneQueueWaits(ctx context.Context, project string) error {
	const stale = `FROM queue_wait WHERE project = ? AND task_id NOT IN
		(SELECT id FROM tasks WHERE project = ? AND state = ?)`
	var any bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 `+stale+`)`, project, project,
		string(model.TaskQueued)).Scan(&any); err != nil {
		return fmt.Errorf("store: read the stale wait kinds of %s: %w", project, err)
	}
	if !any {
		return nil
	}
	return s.Quiet(ctx, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.tx.ExecContext(ctx, `DELETE `+stale, project, project, string(model.TaskQueued)); err != nil {
			return fmt.Errorf("store: delete the stale wait kinds of %s: %w", project, err)
		}
		return nil
	})
}

// QueueWaits reads the stored wait kinds of project's queued tasks.
func (s *Store) QueueWaits(ctx context.Context, project string) (map[model.TaskID]model.WaitKind, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, kind FROM queue_wait WHERE project = ?`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read the wait kinds of %s: %w", project, err)
	}
	type wait struct {
		id   model.TaskID
		kind model.WaitKind
	}
	ws, err := scanAll(rows, func(sc scanner) (wait, error) {
		var id, kind string
		err := sc.Scan(&id, &kind)
		return wait{model.TaskID(id), model.WaitKind(kind)}, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the wait kinds of %s: %w", project, err)
	}
	out := make(map[model.TaskID]model.WaitKind, len(ws))
	for _, w := range ws {
		out[w.id] = w.kind
	}
	return out, nil
}
