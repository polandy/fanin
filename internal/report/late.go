package report

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// late reports whether run id ended by a timeout or a handover of a live task; its worker may still report (WD-10, WD-24).
func (s *Service) late(ctx context.Context, tx *store.Tx, id model.RunID) (bool, error) {
	run, err := tx.Run(ctx, id)
	if err != nil {
		return false, err
	}
	if run.State != model.RunTimedOut && run.State != model.RunRolledOver {
		return false, nil
	}
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil {
		return false, err
	}
	return !task.State.Terminal(), nil
}

// resultHeld reports whether run's result is in the scheduler's hands: the run is reported or its task is gating. A run sent back to work may report again.
func (s *Service) resultHeld(ctx context.Context, tx *store.Tx, run model.Run) (bool, error) {
	if run.Result == nil {
		return false, nil
	}
	if run.State == model.RunReported {
		return true, nil
	}
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil {
		return false, err
	}
	return task.State == model.TaskGating, nil
}

// lateOfReported appends late_result for a further result of a reported run and leaves the first result in place.
func (s *Service) lateOfReported(ctx context.Context, tx *store.Tx, run model.Run, res model.Result) error {
	if err := res.Normalize().Validate(); err != nil {
		return fmt.Errorf("report: result of run %q: %w", run.ID, err)
	}
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil {
		return err
	}
	s.log.WarnContext(ctx, "report: second result kept as late result", "task_id", string(run.TaskID),
		"run_id", string(run.ID), "project", task.Project, "kind", string(res.Kind))
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventLateResult, Project: task.Project, TaskID: run.TaskID,
		RunID: run.ID, Detail: string(res.Kind)})
	return err
}

// normalized is res with kind and reason as trimmed lower-case words and its text fields cut to one line.
func normalized(res model.Result) model.Result {
	res.Kind = model.ResultKind(strings.ToLower(strings.TrimSpace(string(res.Kind))))
	res.Reason = model.BlockedReason(strings.ToLower(strings.TrimSpace(string(res.Reason))))
	return res.Normalize()
}
