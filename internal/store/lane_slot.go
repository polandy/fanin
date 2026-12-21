package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// TakeLaneSlot records task id as an occupant of lane of project; a task that already holds a slot keeps it
// (SCENARIOS FX-4). The caller writes it in the transaction that starts the task's run.
func (t *Tx) TakeLaneSlot(ctx context.Context, project, lane string, id model.TaskID) error {
	if project == "" || lane == "" || id == "" {
		return fmt.Errorf("%w: lane slot of task %q in lane %q of project %q; name all three", ErrInvalid, id, lane, project)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO lane_slots (task_id, project, lane, since) VALUES (?, ?, ?, ?)
		ON CONFLICT (task_id) DO NOTHING`, string(id), project, lane, toDB(t.now)); err != nil {
		return fmt.Errorf("store: take a slot of lane %q of %s for task %q: %w", lane, project, id, err)
	}
	return nil
}

// ReleaseLaneSlot frees the lane slot task id holds and reports whether it held one (SCENARIOS FX-4).
func (t *Tx) ReleaseLaneSlot(ctx context.Context, id model.TaskID) (bool, error) {
	res, err := t.tx.ExecContext(ctx, `DELETE FROM lane_slots WHERE task_id = ?`, string(id))
	if err != nil {
		return false, fmt.Errorf("store: release the lane slot of task %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: release the lane slot of task %q: %w", id, err)
	}
	return n > 0, nil
}

// LaneOccupants returns the tasks that hold a slot of lane of project, in ID order (SCENARIOS FX-4).
func (s *Store) LaneOccupants(ctx context.Context, project, lane string) ([]model.TaskID, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id FROM lane_slots WHERE project = ? AND lane = ? ORDER BY task_id`,
		project, lane)
	if err != nil {
		return nil, fmt.Errorf("store: read the occupants of lane %q of %s: %w", lane, project, err)
	}
	ids, err := scanAll(rows, func(sc scanner) (model.TaskID, error) {
		var id string
		err := sc.Scan(&id)
		return model.TaskID(id), err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the occupants of lane %q of %s: %w", lane, project, err)
	}
	return ids, nil
}

// LaneOccupantsByProject returns the tasks that hold a slot of lane, by project, each in ID order (SCENARIOS FX-4).
func (s *Store) LaneOccupantsByProject(ctx context.Context, lane string) (map[string][]model.TaskID, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, task_id FROM lane_slots WHERE lane = ? ORDER BY project, task_id`,
		lane)
	if err != nil {
		return nil, fmt.Errorf("store: read the occupants of lane %q: %w", lane, err)
	}
	type slot struct {
		project string
		id      model.TaskID
	}
	slots, err := scanAll(rows, func(sc scanner) (slot, error) {
		var sl slot
		err := sc.Scan(&sl.project, &sl.id)
		return sl, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the occupants of lane %q: %w", lane, err)
	}
	out := map[string][]model.TaskID{}
	for _, sl := range slots {
		out[sl.project] = append(out[sl.project], sl.id)
	}
	return out, nil
}
