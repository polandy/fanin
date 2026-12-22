package owner

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// CloseStale closes the open stuck questions of a task that is no longer stuck, and every open question of a done
// or canceled one; closed reports whether it did (see SCENARIOS OA-18).
func (s *Service) CloseStale(ctx context.Context, id model.TaskID) (closed bool, err error) {
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		closed = false
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		q, err := tx.OpenTaskQuestion(ctx, id)
		ended := task.State.Terminal()
		if errors.Is(err, store.ErrNotFound) || (err == nil && q.Kind != model.QuestionStuck && !ended) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, stuck, err := stuckQuestion(ctx, tx, task, model.StopOther); err != nil || stuck {
			return err
		}
		closed = true
		answer := fmt.Sprintf("%s%s is %s", StaleAnswer, id, task.State)
		if ended {
			return closeQuestions(ctx, tx, id, answer)
		}
		return tx.CloseTaskQuestions(ctx, id, model.QuestionStuck, answer)
	})
	if err != nil {
		return false, fmt.Errorf("owner: close the stale questions of task %q: %w", id, err)
	}
	return closed, nil
}

// waiting reads task id, which must be needs_owner, and its latest run, which is zero when it has none.
func waiting(ctx context.Context, tx *store.Tx, id model.TaskID, cmd string) (model.Task, model.Run, error) {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return task, model.Run{}, err
	}
	if task.State != model.TaskNeedsOwner {
		return task, model.Run{}, fmt.Errorf("%w: task %q is %s; %s takes a %s task", ErrNotWaiting, id, task.State,
			cmd, model.TaskNeedsOwner)
	}
	run, err := tx.LatestRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return task, model.Run{}, nil
	}
	return task, run, err
}

// reportedNothing reports whether run is reported with a nothing result.
func reportedNothing(run model.Run) bool {
	return run.State == model.RunReported && run.Result != nil && run.Result.Kind == model.ResultNothing
}

// reportedPR reports whether run is reported with a done_pr result.
func reportedPR(run model.Run) bool {
	return run.State == model.RunReported && run.Result != nil && run.Result.Kind == model.ResultDonePR
}

// hasPR reports whether task has a PR to gate: its own PR, or the one its latest run reported.
func hasPR(task model.Task, run model.Run) bool {
	return task.PR > 0 || reportedPR(run)
}

// retryGateTx moves a needs_owner task whose run reported a PR back to running and appends gate_retried, so the
// scheduler gates the PR again (see SCENARIOS OA-17).
func retryGateTx(ctx context.Context, tx *store.Tx, id model.TaskID, reason string) error {
	task, run, err := waiting(ctx, tx, id, StuckRetryGate)
	if err != nil {
		return err
	}
	if !hasPR(task, run) {
		return fmt.Errorf("%w: task %q has no PR and its latest run reported none; resume it or mark it done", ErrNotWaiting, id)
	}
	detail := withReason(RetryGateDetail, reason)
	if err := closeQuestions(ctx, tx, id, detail); err != nil {
		return err
	}
	if err := tx.SetTaskState(ctx, id, model.TaskRunning, detail); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateRetried, Project: task.Project, TaskID: id,
		RunID: run.ID, Detail: detail})
	return err
}

// AdoptDetail starts the gate_retried detail of an adopted foreign head; the reason follows after ": " (GH-64).
const AdoptDetail = "adopted the reported branch"

// adoptTx makes branch and the PR the latest run reported the task's own, the run's branch too, and gates the PR
// again; the branch must be the head the question named (GH-64).
func adoptTx(ctx context.Context, tx *store.Tx, id model.TaskID, branch, reason string) error {
	task, run, err := waiting(ctx, tx, id, StuckAdoptPrefix+branch)
	if err != nil {
		return err
	}
	ev, err := tx.LastTaskEvent(ctx, id, model.EventTaskState)
	if err != nil {
		return err
	}
	if !reportedPR(run) || ev.Attrs[model.AttrAdoptBranch] != branch {
		return fmt.Errorf("%w: task %q asks to adopt %q, not %q; answer with the offered option", ErrNotWaiting, id,
			ev.Attrs[model.AttrAdoptBranch], branch)
	}
	if err := tx.SetTaskBranch(ctx, id, branch); err != nil {
		return err
	}
	if err := tx.SetTaskPR(ctx, id, run.Result.PR); err != nil {
		return err
	}
	if err := tx.SetRunBranch(ctx, run.ID, branch); err != nil {
		return err
	}
	detail := withReason(AdoptDetail+" "+branch, reason)
	if err := closeQuestions(ctx, tx, id, detail); err != nil {
		return err
	}
	if err := tx.SetTaskState(ctx, id, model.TaskRunning, detail); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateRetried, Project: task.Project, TaskID: id,
		RunID: run.ID, Detail: detail})
	return err
}

// markDoneTx ends a needs_owner task done and its open run canceled, then appends task_marked_done (see SCENARIOS
// OA-17).
func markDoneTx(ctx context.Context, tx *store.Tx, id model.TaskID, reason string) error {
	task, run, err := waiting(ctx, tx, id, StuckMarkDone)
	if err != nil {
		return err
	}
	detail := withReason(MarkDoneDetail, reason)
	var runID model.RunID
	if run.ID != "" && !run.State.Terminal() {
		runID = run.ID
	}
	if err := cancelRun(ctx, tx, id, MarkDoneDetail); err != nil {
		return err
	}
	if err := closeQuestions(ctx, tx, id, detail); err != nil {
		return err
	}
	if err := tx.SetTaskState(ctx, id, model.TaskDone, detail); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskMarkedDone, Project: task.Project, TaskID: id,
		RunID: runID, Detail: detail})
	return err
}

// keepsTask reports whether the owner accepted a blocker of task or it has an open PR, so no stuck question
// recommends cancel (see SCENARIOS OA-54, OA-60).
func keepsTask(ctx context.Context, tx *store.Tx, task model.Task) (bool, error) {
	if ok, err := acceptedBlocker(ctx, tx, task.ID); err != nil || ok {
		return ok, err
	}
	run, err := tx.LatestRun(ctx, task.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	return task.PR != 0 || (run.Result != nil && run.Result.PR != 0), nil
}
