package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// TaskFile reads the result file of a task; a task without one is ErrNotFound.
func (s *Store) TaskFile(ctx context.Context, id model.TaskID) (model.TaskFile, error) {
	var (
		f           model.TaskFile
		task, run   string
		storedAtRaw int64
	)
	err := s.db.QueryRowContext(ctx, `SELECT task_id, run_id, name, body, stored_at FROM task_files WHERE task_id = ?`,
		string(id)).Scan(&task, &run, &f.Name, &f.Body, &storedAtRaw)
	if err != nil {
		return model.TaskFile{}, notFound(err, "result file of task", string(id))
	}
	f.TaskID, f.RunID, f.StoredAt = model.TaskID(task), model.RunID(run), fromDB(storedAtRaw)
	return f, nil
}

// putTaskFile stores res's file as the result file of the run's task; a newer one replaces the older.
func (t *Tx) putTaskFile(ctx context.Context, run model.Run, res model.Result) error {
	if res.Kind != model.ResultFile || res.Content == "" {
		return nil
	}
	_, err := t.tx.ExecContext(ctx, `INSERT INTO task_files (task_id, run_id, name, body, stored_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (task_id) DO UPDATE SET run_id = excluded.run_id, name = excluded.name, body = excluded.body,
		stored_at = excluded.stored_at`, string(run.TaskID), string(run.ID), res.File, res.Content, toDB(t.now))
	if err != nil {
		return fmt.Errorf("store: put the result file of run %q: %w", run.ID, err)
	}
	return nil
}
