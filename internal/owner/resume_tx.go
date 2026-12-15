package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// resumeTx queues paused, blocked or failed task id again inside tx (SCENARIOS OA-11).
func resumeTx(ctx context.Context, tx *store.Tx, id model.TaskID, reason string) error {
	return resumeAs(ctx, tx, id, reason, nil)
}

// resumeAs is resumeTx whose task_resumed carries attrs.
func resumeAs(ctx context.Context, tx *store.Tx, id model.TaskID, reason string, attrs model.Attrs) error {
	return resumeKeeping(ctx, tx, id, reason, attrs)
}

// resumeKeeping is resumeAs that leaves open the questions of the kinds keep.
func resumeKeeping(ctx context.Context, tx *store.Tx, id model.TaskID, reason string, attrs model.Attrs,
	keep ...model.QuestionKind) error {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if !slices.Contains([]model.TaskState{model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed}, task.State) &&
		!neverStarted(ctx, tx, task) {
		return fmt.Errorf("%w: task %q is %s; resume takes a %s, %s or %s task, or a running one whose run never started",
			ErrNotResumable, id, task.State, model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed)
	}
	return resumeBody(ctx, tx, task, reason, attrs, keep...)
}

// resumeBody cancels task's open run, closes its questions but those of the kinds keep, queues it and appends
// task_resumed, whatever its state.
func resumeBody(ctx context.Context, tx *store.Tx, task model.Task, reason string, attrs model.Attrs,
	keep ...model.QuestionKind) error {
	id := task.ID
	detail := withReason(ResumeDetail, reason)
	var runID model.RunID
	run, err := tx.LatestRun(ctx, id)
	switch {
	case err == nil:
		if !run.State.Terminal() {
			runID = run.ID
		}
	case !errors.Is(err, store.ErrNotFound):
		return err
	}
	if err := cancelRun(ctx, tx, id, detail); err != nil {
		return err
	}
	if err := closeQuestionsExcept(ctx, tx, id, detail, keep...); err != nil {
		return err
	}
	if err := tx.SetTaskState(ctx, id, model.TaskQueued, detail); err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: task.Project, TaskID: id,
		RunID: runID, Detail: detail, Attrs: attrs})
	return err
}

// shipOffer reports whether the stuck question of task, whose last task_state is ev, offers StuckShip and what it
// then recommends: a task paused at its run limit whose stopped run's branch fanind read (AW-52).
func shipOffer(ctx context.Context, tx *store.Tx, task model.Task, ev model.Event) (bool, string, error) {
	if task.State != model.TaskPaused || ev.Attrs[model.AttrReason] == "" {
		return false, "", nil
	}
	run, err := tx.LatestRun(ctx, task.ID)
	if err != nil {
		return false, "", ignoreNotFound(err)
	}
	saved, err := tx.LastTaskEvent(ctx, task.ID, model.EventWorkSaved)
	if err != nil || saved.RunID != run.ID {
		return false, "", ignoreNotFound(err)
	}
	switch n, read := saved.Attrs[model.AttrCommits]; {
	case !read:
		return true, StuckResume, nil // an unreadable branch is never a verdict on the work
	case n == "0":
		return true, StuckCancel, nil
	}
	return true, StuckShip, nil
}

// ignoreNotFound is err unless it is store.ErrNotFound.
func ignoreNotFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}
