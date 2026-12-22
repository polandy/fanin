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

// MoveDetail starts the task_moved detail; the placement and its reference follow (see SCENARIOS OA-55).
const MoveDetail = "moved by the owner: "

// MoveTask moves the queued or paused task id within its project's queue and logs task_moved (see SCENARIOS OA-55).
// ref names the other task of a before or after move and is empty for top and bottom.
func (s *Service) MoveTask(ctx context.Context, id model.TaskID, place model.Placement, ref model.TaskID) error {
	if _, rankOnly := place.RankOnly(); rankOnly {
		return fmt.Errorf("owner: move task %q: %w: %q is for a batch undo; use %s",
			id, ErrInvalidPlacement, place, joinPlacements())
	}
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return moveTx(ctx, tx, id, place, ref)
	}); err != nil {
		return fmt.Errorf("owner: move task %q: %w", id, err)
	}
	return nil
}

func moveTx(ctx context.Context, tx *store.Tx, id model.TaskID, place model.Placement, ref model.TaskID) error {
	if _, err := model.ParsePlacement(string(place)); err != nil {
		return fmt.Errorf("%w: %q; use %s", ErrInvalidPlacement, place, joinPlacements())
	}
	if place.NeedsRef() == (ref == "") || ref == id {
		return fmt.Errorf("%w: %s %q; before and after name another task, top and bottom name none",
			ErrInvalidPlacement, place, ref)
	}
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if err := checkMovable(task); err != nil {
		return err
	}
	if ref != "" {
		other, err := tx.Task(ctx, ref)
		if err != nil {
			return err
		}
		if other.Project != task.Project {
			return fmt.Errorf("%w: task %q is in project %s and %q in %s; a move stays within one project",
				ErrCrossProject, id, task.Project, ref, other.Project)
		}
		if err := checkMovable(other); err != nil {
			return err
		}
	}
	if err := tx.MoveTask(ctx, id, place, ref); err != nil {
		if errors.Is(err, store.ErrMixedLane) {
			return fmt.Errorf("%w: %w", ErrMixedLane, err)
		}
		return err
	}
	detail := string(place)
	if ref != "" {
		detail += " " + string(ref)
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskMoved, Project: task.Project, TaskID: id,
		Detail: MoveDetail + detail})
	return err
}

func checkMovable(t model.Task) error {
	if !slices.Contains([]model.TaskState{model.TaskQueued, model.TaskPaused}, t.State) {
		return fmt.Errorf("%w: task %q is %s; only a queued or paused task is in the queue", ErrNotMovable, t.ID, t.State)
	}
	return nil
}

func joinPlacements() string {
	names := make([]string, len(model.MovePlacements))
	for i, p := range model.MovePlacements {
		names[i] = string(p)
	}
	return strings.Join(names, ", ")
}
