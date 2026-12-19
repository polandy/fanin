package owner

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ErrInvalidLane is a lane change to a name that is no lane of the task's project, or in a project without lanes.
var ErrInvalidLane = errors.New("owner: invalid lane")

// noLane names the lane of a task that had none, in the task_edited detail.
const noLane = "none"

// LaneCheck returns nil when lane is a lane of project, else an error naming the lanes (SCENARIOS CH-66).
type LaneCheck func(project, lane string) error

// SetLaneCheck sets the check of a lane name against the config; call it before serving. Without one every lane is
// refused.
func (s *Service) SetLaneCheck(f LaneCheck) { s.laneCheck = f }

// SetLane re-tags the queued task id into lane and logs task_edited with "edited: lane <old> -> <new>" (SCENARIOS
// CH-66).
func (s *Service) SetLane(ctx context.Context, id model.TaskID, lane string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		if s.laneCheck == nil {
			return fmt.Errorf("%w: no lane check is set", ErrInvalidLane)
		}
		if err := s.laneCheck(task.Project, lane); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidLane, err)
		}
		if task.State != model.TaskQueued {
			return fmt.Errorf("%w: task %q is %s; only a queued task changes its lane", ErrNotQueued, id, task.State)
		}
		before, err := tx.TaskLane(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.SetTaskLane(ctx, id, lane); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskEdited, Project: task.Project, TaskID: id,
			Detail: model.EditDetail + model.EditFieldLane + " " + cmp.Or(before, noLane) + " -> " + lane})
		return err
	}); err != nil {
		return fmt.Errorf("owner: set lane of task %q: %w", id, err)
	}
	return nil
}
