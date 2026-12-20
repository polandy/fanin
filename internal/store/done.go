package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// DoneSince returns the newest limit tasks in state done that finished at or after since, the least recently
// updated first, and how many done tasks that leaves out.
func (s *Store) DoneSince(ctx context.Context, since time.Time, limit int) ([]model.Task, int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE state = ? AND updated_at >= ?
		ORDER BY updated_at DESC, id DESC LIMIT ?`, string(model.TaskDone), toDB(since), limit)
	if err != nil {
		return nil, 0, fmt.Errorf("store: read done tasks since %s: %w", since.Format(time.RFC3339), err)
	}
	tasks, err := scanAll(rows, scanTask)
	if err != nil {
		return nil, 0, err
	}
	slices.Reverse(tasks)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE state = ?`, string(model.TaskDone)).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: count done tasks: %w", err)
	}
	return tasks, total - len(tasks), nil
}

// DoneIDsOf returns the tasks of ids that are done, in one read.
func (s *Store) DoneIDsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]bool, error) {
	out := map[model.TaskID]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := taskMarks(ids)
	marks = placeholders(2, len(ids))
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tasks WHERE state = ?1 AND id IN (`+marks+`)
		UNION SELECT id FROM task_tombstones WHERE state = ?1 AND id IN (`+marks+`)`,
		append([]any{string(model.TaskDone)}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("store: read which of %d tasks are done: %w", len(ids), err)
	}
	got, err := scanAll(rows, func(sc scanner) (model.TaskID, error) {
		var id model.TaskID
		return id, sc.Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	for _, id := range got {
		out[id] = true
	}
	return out, nil
}

// LatestVerdictsOf returns the newest gate_verdict event of each task of ids, in one read; a task without one is absent.
func (s *Store) LatestVerdictsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.Event, error) {
	return s.LatestEventsOf(ctx, model.EventGateVerdict, ids)
}

// LatestEventsOf returns the newest event of type typ of each task of ids, in one read; a task without one is absent.
func (s *Store) LatestEventsOf(ctx context.Context, typ model.EventType, ids []model.TaskID) (map[model.TaskID]model.Event,
	error) {
	out := map[model.TaskID]model.Event{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := taskMarks(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.seq IN (
		SELECT MAX(seq) FROM events WHERE +type_id = `+typeID+` AND task_id IN (`+marks+`) GROUP BY task_id)`,
		append([]any{string(typ)}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("store: read the %s events of %d tasks: %w", typ, len(ids), err)
	}
	evs, err := s.evq().all(ctx, rows)
	if err != nil {
		return nil, err
	}
	for _, ev := range evs {
		out[ev.TaskID] = ev
	}
	return out, nil
}
