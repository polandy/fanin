package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// endOpenRuns cancels every run of task id that is not terminal, as the task enters state to (WD-22).
func (t *Tx) endOpenRuns(ctx context.Context, id model.TaskID, to model.TaskState) error {
	runs, err := t.Runs(ctx, id)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.State.Terminal() {
			continue
		}
		if err := t.SetRunState(ctx, r.ID, model.RunCanceled, fmt.Sprintf("task %s", to)); err != nil {
			return fmt.Errorf("store: end run %q of task %q: %w", r.ID, id, err)
		}
	}
	return nil
}
