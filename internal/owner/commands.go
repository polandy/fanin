package owner

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// goDetail is the log line of the owner's go.
const goDetail = "owner go: merge"

// Go releases a task that waits in gating for the owner's go and appends owner_go (see SCENARIOS OA-6).
func (s *Service) Go(ctx context.Context, id model.TaskID) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		if task.State != model.TaskGating {
			return fmt.Errorf("%w: task %q is %s; go releases only a task in %s", ErrNotReady, id, task.State,
				model.TaskGating)
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerGo, Project: task.Project, TaskID: id,
			Detail: goDetail})
		return err
	})
	if err != nil {
		return fmt.Errorf("owner: go on task %q: %w", id, err)
	}
	return nil
}

// cancelRun ends the task's latest run canceled when it is still open.
func cancelRun(ctx context.Context, tx *store.Tx, id model.TaskID, reason string) error {
	run, err := tx.LatestRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil || run.State.Terminal() {
		return err
	}
	return tx.SetRunState(ctx, run.ID, model.RunCanceled, reason)
}

// closeQuestions answers each open question of the task with answer, so they leave the owner's list.
func closeQuestions(ctx context.Context, tx *store.Tx, id model.TaskID, answer string) error {
	for {
		q, err := tx.OpenTaskQuestion(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.AnswerQuestion(ctx, q.ID, answer, model.AnsweredByFanin); err != nil {
			return err
		}
	}
}

// LiftHold lifts one active hold (see SCENARIOS MG-4).
func (s *Service) LiftHold(ctx context.Context, id string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.LiftHold(ctx, id)
	}); err != nil {
		return fmt.Errorf("owner: lift hold %q: %w", id, err)
	}
	return nil
}

// Pause sets the project's pause flag; the next worker start consumes it. ok is false when it was already set
// (see SCENARIOS FP-2, CH-3).
func (s *Service) Pause(ctx context.Context, project string) (ok bool, err error) {
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		ok, err = tx.RequestPause(ctx, project)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("owner: pause project %q: %w", project, err)
	}
	return ok, nil
}

// Resume clears the project's pause flag and lets it run workers again.
func (s *Service) Resume(ctx context.Context, project string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.Resume(ctx, project)
	}); err != nil {
		return fmt.Errorf("owner: resume project %q: %w", project, err)
	}
	return nil
}

// AddCIHold opens a ci hold by hand on project with fix as its fix task, for a red base no merge opened a hold for
// (see SCENARIOS MG-8, CH-8). The fix task must be an unfinished task of the project; a project holds one ci hold
// per fix task.
func (s *Service) AddCIHold(ctx context.Context, project string, fix model.TaskID, reason string) (string, error) {
	var id string
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, fix)
		if err != nil {
			return err
		}
		if task.Project != project || task.State.Terminal() || task.State == model.TaskPostMerge {
			return fmt.Errorf("%w: task %q is %s in project %q; name an unfinished task of project %q", ErrBadFixTask,
				fix, task.State, task.Project, project)
		}
		holds, err := tx.Holds(ctx, project)
		if err != nil {
			return err
		}
		for _, h := range holds {
			if h.Kind == model.HoldCI && h.FixTask == fix {
				return fmt.Errorf("%w: task %q is already the fix task of ci hold %s; lift it with fanin hold lift %s",
					ErrBadFixTask, fix, h.ID, h.ID)
			}
		}
		id, err = tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldCI, Reason: reason, FixTask: fix})
		return err
	})
	if err != nil {
		return "", fmt.Errorf("owner: add ci hold on project %q: %w", project, err)
	}
	return id, nil
}
