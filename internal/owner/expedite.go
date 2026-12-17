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
	_, err := s.ExpediteMatched(ctx, id, reason, model.ExpediteOpts{})
	return err
}

// ExpediteMatched is Expedite that answers with the open lane task id duplicates, if any: a task that shares a test,
// a test file or the cause key with an open lane task stays queued behind it unless opts.Force is set (SCENARIOS
// CH-39). opts.Now also marks the task to start at the next dispatch pass (OA-95); a task already in the lane only
// takes that mark.
func (s *Service) ExpediteMatched(ctx context.Context, id model.TaskID, reason string,
	opts model.ExpediteOpts) (model.FixMatch, error) {
	var match model.FixMatch
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		match, err = expediteTx(ctx, tx, id, strings.TrimSpace(reason), opts)
		return err
	}); err != nil {
		return model.FixMatch{}, fmt.Errorf("owner: expedite task %q: %w", id, err)
	}
	return match, nil
}

func expediteTx(ctx context.Context, tx *store.Tx, id model.TaskID, reason string,
	opts model.ExpediteOpts) (model.FixMatch, error) {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return model.FixMatch{}, err
	}
	if reason == "" {
		return model.FixMatch{}, fmt.Errorf("%w: pass --reason with why task %q starts now", ErrReasonRequired, id)
	}
	if !slices.Contains([]model.TaskState{model.TaskQueued, model.TaskPaused}, task.State) {
		return model.FixMatch{}, fmt.Errorf("%w: task %q is %s; expedite takes a %s or %s task", ErrNotExpeditable, id,
			task.State, model.TaskQueued, model.TaskPaused)
	}
	var match model.FixMatch
	var dup bool
	if !task.FixLane {
		cause := model.CauseOfText("", task.Title+"\n"+task.Prompt)
		if match, dup, err = tx.EnterFixLane(ctx, id, task.Prompt != "", cause, opts.Force); err != nil {
			return model.FixMatch{}, err
		}
	}
	if task.State == model.TaskPaused {
		if err := tx.SetTaskState(ctx, id, model.TaskQueued, model.ExpediteDetail+reason); err != nil {
			return model.FixMatch{}, err
		}
	}
	if dup {
		return match, nil
	}
	detail, attrs := model.ExpediteDetail+reason, model.Attrs(nil)
	if opts.Now {
		if err := tx.SetTaskStartNow(ctx, id); err != nil {
			return model.FixMatch{}, err
		}
		detail, attrs = detail+model.ExpediteNowSuffix, model.Attrs{model.AttrStartNow: model.AttrTrue}
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskExpedited, Project: task.Project, TaskID: id,
		Detail: detail, Attrs: attrs})
	if err != nil {
		return model.FixMatch{}, err
	}
	return model.FixMatch{}, intervene(ctx, tx, task.Project, id, model.InterventionTaskExpedite)
}
