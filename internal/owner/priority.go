package owner

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// PriorityDetail starts the task_prioritized detail; "<old> -> <new>" follows (see SCENARIOS OA-20).
const PriorityDetail = "priority set by the owner: "

// SetPriority sets the dispatch priority of the queued task id and logs task_prioritized (see SCENARIOS OA-20).
func (s *Service) SetPriority(ctx context.Context, id model.TaskID, p model.Priority) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return priorityTx(ctx, tx, id, p)
	}); err != nil {
		return fmt.Errorf("owner: set priority of task %q: %w", id, err)
	}
	return nil
}

func priorityTx(ctx context.Context, tx *store.Tx, id model.TaskID, p model.Priority) error {
	if _, err := model.ParsePriority(string(p)); err != nil {
		return fmt.Errorf("%w: %q; use %s, %s or %s", ErrInvalidPriority, p, model.PriorityHigh, model.PriorityNormal,
			model.PriorityLow)
	}
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if task.State != model.TaskQueued {
		return fmt.Errorf("%w: task %q is %s; only a queued task changes its priority", ErrNotQueued, id, task.State)
	}
	if err := tx.SetTaskPriority(ctx, id, p); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskPrioritized, Project: task.Project, TaskID: id,
		Detail: PriorityDetail + string(task.Priority) + " -> " + string(p)})
	return err
}
