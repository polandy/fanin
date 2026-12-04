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
	// ErrFixLaneBusy is an expedite while another task holds the project's fix lane.
	ErrFixLaneBusy = errors.New("owner: fix lane busy")
	// ErrReasonRequired is an expedite without a reason.
	ErrReasonRequired = errors.New("owner: reason required")
)

// Expedite puts the queued or paused task id in the fix lane for good and logs task_expedited with the reason
// (see SCENARIOS OA-32). The task then passes the PR limits and takes the lane's slot; holds still stop it. A paused
// task is queued again. Another task in the lane refuses it.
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
	tasks, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.ID != id && t.FixLane && !t.State.Terminal() && t.State != model.TaskPostMerge {
			return fmt.Errorf("%w: task %q holds the fix lane of project %q (%s); wait for it or cancel it",
				ErrFixLaneBusy, t.ID, task.Project, t.State)
		}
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
