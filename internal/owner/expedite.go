package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Errors of Expedite; the API maps them to status codes.
var (
	// ErrNotExpeditable is an expedite of a task that is not queued or paused.
	ErrNotExpeditable = errors.New("owner: task cannot be expedited")
	// ErrReasonRequired is an expedite without a reason.
	ErrReasonRequired = errors.New("owner: reason required")
)

// Expedite puts the queued or paused task id in the fix lane for good and logs task_expedited with the reason
// (see SCENARIOS OA-32). The task then passes the PR limits and takes a lane slot; holds still stop it. A paused
// task is queued again. With every lane slot taken the task waits in lane order (CH-21); it is never refused.
func (s *Service) Expedite(ctx context.Context, id model.TaskID, reason string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return expediteTx(ctx, tx, id, strings.TrimSpace(reason))
	}); err != nil {
		return fmt.Errorf("owner: expedite task %q: %w", id, err)
	}
	return nil
}

func expediteTx(ctx context.Context, tx *store.Tx, id model.TaskID, reason string) error {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if reason == "" {
		return fmt.Errorf("%w: pass --reason with why task %q starts now", ErrReasonRequired, id)
	}
	if !slices.Contains([]model.TaskState{model.TaskQueued, model.TaskPaused}, task.State) {
		return fmt.Errorf("%w: task %q is %s; expedite takes a %s or %s task", ErrNotExpeditable, id, task.State,
			model.TaskQueued, model.TaskPaused)
	}
	if err := tx.SetTaskFixLane(ctx, id, task.Prompt != ""); err != nil {
		return err
	}
	if task.State == model.TaskPaused {
		if err := tx.SetTaskState(ctx, id, model.TaskQueued, model.ExpediteDetail+reason); err != nil {
			return err
		}
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskExpedited, Project: task.Project, TaskID: id,
		Detail: model.ExpediteDetail + reason})
	return err
}
