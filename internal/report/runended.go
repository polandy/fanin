package report

import (
	"context"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// RunEnded reports whether run id is over for its verify: its state is final, or its task merged, ended or
// failed (SCENARIOS VF-64). The reason names the state; an unreadable store is an error, never an answer.
func (s *Service) RunEnded(ctx context.Context, id model.RunID) (string, bool, error) {
	var reason string
	err := s.st.Quiet(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, err := tx.Run(ctx, id)
		if err != nil {
			return err
		}
		if run.State.Terminal() {
			reason = "run " + string(run.State)
			return nil
		}
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil {
			return err
		}
		if task.State.Terminal() || task.State == model.TaskPostMerge || task.State == model.TaskFailed {
			reason = "task " + string(task.State)
		}
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return reason, reason != "", nil
}
