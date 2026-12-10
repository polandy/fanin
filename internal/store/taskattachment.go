package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// TaskAttachments lists the attachments of a task by name, without their bodies.
func (s *Store) TaskAttachments(ctx context.Context, id model.TaskID) ([]model.TaskAttachment, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT run_id, name, stored_at FROM task_attachments WHERE task_id = ? ORDER BY name`, string(id))
	if err != nil {
		return nil, fmt.Errorf("store: list the attachments of task %q: %w", id, err)
	}
	defer func() { _ = rows.Close() }()
	var out []model.TaskAttachment
	for rows.Next() {
		var (
			a   model.TaskAttachment
			run string
			at  int64
		)
		if err := rows.Scan(&run, &a.Name, &at); err != nil {
			return nil, fmt.Errorf("store: scan an attachment of task %q: %w", id, err)
		}
		a.TaskID, a.RunID, a.StoredAt = id, model.RunID(run), fromDB(at)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list the attachments of task %q: %w", id, err)
	}
	return out, nil
}

// TaskAttachment reads one attachment of a task; a missing one is ErrNotFound.
func (s *Store) TaskAttachment(ctx context.Context, id model.TaskID, name string) (model.TaskAttachment, error) {
	a := model.TaskAttachment{TaskID: id, Name: name}
	var (
		run string
		at  int64
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT run_id, body, stored_at FROM task_attachments WHERE task_id = ? AND name = ?`,
		string(id), name).Scan(&run, &a.Body, &at)
	if err != nil {
		return model.TaskAttachment{}, notFound(err, "attachment "+name+" of task", string(id))
	}
	a.RunID, a.StoredAt = model.RunID(run), fromDB(at)
	return a, nil
}

// putAttachments stores the attachments of res under the run's task; a newer file replaces one of the same name.
func (t *Tx) putAttachments(ctx context.Context, run model.Run, res model.Result) error {
	for _, a := range res.Attachments {
		_, err := t.tx.ExecContext(ctx, `INSERT INTO task_attachments (task_id, name, run_id, body, stored_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (task_id, name) DO UPDATE SET run_id = excluded.run_id,
			body = excluded.body, stored_at = excluded.stored_at`,
			string(run.TaskID), a.Name, string(run.ID), a.Data, toDB(t.now))
		if err != nil {
			return fmt.Errorf("store: put attachment %q of run %q: %w", a.Name, run.ID, err)
		}
	}
	return nil
}
