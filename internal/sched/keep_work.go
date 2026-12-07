package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// keepWorkAttrs marks a stuck question's task_state with resume when there is work to keep: keep is set, or the
// task has an open PR (AW-48).
func (s *Scheduler) keepWorkAttrs(ctx context.Context, id model.TaskID, keep bool) (model.Attrs, error) {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("sched: read task %s for its stuck question: %w", id, err)
	}
	if keep || task.PR != 0 {
		return model.Attrs{model.AttrResume: model.AttrTrue}, nil
	}
	return nil, nil
}
