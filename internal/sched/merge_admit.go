package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// admitFixLane records the admission of j's merge past ci hold h when its task is in the fix lane; admitted is
// false for any other task. An unreadable task holds the merge as an error (SCENARIOS MG-19).
func (s *Scheduler) admitFixLane(ctx context.Context, j mergeJob, h model.Hold) (admitted bool, end mergeEnd) {
	t, err := s.d.Store.Task(ctx, j.run.TaskID)
	if err != nil {
		return false, mergeEnd{err: fmt.Errorf("read task %s for the ci hold admission: %w", j.run.TaskID, err)}
	}
	if !t.FixLane {
		return false, mergeEnd{}
	}
	detail := fmt.Sprintf(model.MergeAdmittedDetail, h.ID)
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMergeAdmitted, Project: j.p.Name,
			TaskID: j.run.TaskID, RunID: j.run.ID, Detail: detail})
		return err
	})
	if err != nil {
		return false, mergeEnd{err: fmt.Errorf("record the admission of %s: %w", j.run.TaskID, err)}
	}
	s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, "sched: "+detail, "hold", h.ID)
	return true, mergeEnd{}
}
