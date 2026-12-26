package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// requireNoLiveRun refuses run while another live run of its project holds its slot (slot 0 is no slot).
func (t *Tx) requireNoLiveRun(ctx context.Context, project string, run model.Run) error {
	if run.Slot < 1 {
		return nil
	}
	rows, err := t.tx.QueryContext(ctx, `SELECT id, task_id, slot, state FROM runs WHERE slot = ? AND id != ?
		AND task_id IN (SELECT id FROM tasks WHERE project = ?)`, run.Slot, string(run.ID), project)
	if err != nil {
		return fmt.Errorf("store: read the runs of slot %d before run %q: %w", run.Slot, run.ID, err)
	}
	others, err := scanAll(rows, func(sc scanner) (model.Run, error) {
		var o model.Run
		err := sc.Scan(&o.ID, &o.TaskID, &o.Slot, &o.State)
		return o, err
	})
	if err != nil {
		return err
	}
	for _, o := range others {
		if !o.State.Terminal() {
			return fmt.Errorf("%w: run %q (%s) of task %q holds slot %d, so run %q of task %q cannot start; end it first",
				ErrRunLive, o.ID, o.State, o.TaskID, o.Slot, run.ID, run.TaskID)
		}
	}
	return nil
}

// EndedTaskSlots returns the slots of the live runs of the project's ended tasks; it reads no run result, so one
// that does not decode cannot hide a slot.
func (s *Store) EndedTaskSlots(ctx context.Context, project string) ([]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.slot, r.state, t.state FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE t.project = ? AND r.slot >= 1`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read the live slots of the ended tasks of %q: %w", project, err)
	}
	held, err := scanAll(rows, func(sc scanner) (int, error) {
		var slot int
		var run model.RunState
		var task model.TaskState
		if err := sc.Scan(&slot, &run, &task); err != nil {
			return 0, err
		}
		if task.Terminal() && !run.Terminal() {
			return slot, nil
		}
		return 0, nil
	})
	if err != nil {
		return nil, err
	}
	var slots []int
	for _, slot := range held {
		if slot > 0 {
			slots = append(slots, slot)
		}
	}
	return slots, nil
}
