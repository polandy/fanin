package report

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// late reports whether run id ended by a timeout or a handover; its worker may still report (SCENARIOS WD-10).
func (s *Service) late(ctx context.Context, tx *store.Tx, id model.RunID) (bool, error) {
	run, err := tx.Run(ctx, id)
	if err != nil {
		return false, err
	}
	return run.State == model.RunTimedOut || run.State == model.RunRolledOver, nil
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

// unchanged turns the store's refusal of a late result it holds already into ErrUnchanged.
func unchanged(err error) error {
	if errors.Is(err, store.ErrAlreadyRecorded) {
		return ErrUnchanged
	}
	return err
}

// unchangedError is ErrUnchanged; errors.Is also matches ErrResultStands, so a result.json feeder that tolerates the
// one tolerates the other.
type unchangedError struct{}

func (unchangedError) Error() string { return "report: unchanged" }

func (unchangedError) Is(target error) bool { return target == ErrResultStands }

// sameResult reports whether a and b are one result once Normalize and the trimming of Reason are applied.
func sameResult(a, b model.Result) bool {
	a, b = a.Normalize(), b.Normalize()
	a.Reason = model.BlockedReason(strings.TrimSpace(string(a.Reason)))
	b.Reason = model.BlockedReason(strings.TrimSpace(string(b.Reason)))
	return a == b
}
