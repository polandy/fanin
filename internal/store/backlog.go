package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// BacklogPullDetail is the task_state detail of a backlog task fanin queued for a free slot (SCENARIOS CH-121).
const BacklogPullDetail = "pulled from the backlog by fanin: a slot was free"

// Backlog returns the backlog tasks of project, oldest first.
func (s *Store) Backlog(ctx context.Context, project string) ([]model.Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+currentColumns+` FROM tasks WHERE state = ? AND project = ?
		ORDER BY created_at, id`, string(model.TaskBacklog), project)
	if err != nil {
		return nil, fmt.Errorf("store: read the backlog of project %q: %w", project, err)
	}
	return scanAll(rows, scanCurrentTask)
}

// MilestoneOpen reports whether project has an open milestone: one that was activated and is not closed.
func (s *Store) MilestoneOpen(ctx context.Context, project string) (bool, error) {
	args := []any{project}
	for _, st := range model.OpenMilestoneStates {
		args = append(args, string(st))
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM milestones WHERE project = ? AND state IN (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(model.OpenMilestoneStates)), ", ")+`)`, args...).Scan(&n); err != nil {
		return false, fmt.Errorf("store: read the open milestone of project %q: %w", project, err)
	}
	return n > 0, nil
}

// PulledWaiting reports whether a task of project that PullBacklog queued is still queued without a run.
func (s *Store) PulledWaiting(ctx context.Context, project string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks t WHERE t.project = ? AND t.state = ?
		AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.task_id = t.id)
		AND (SELECT e.detail FROM events e WHERE e.task_id = t.id AND e.type_id = `+typeID+`
			ORDER BY e.seq DESC LIMIT 1) = ?`, project, string(model.TaskQueued), string(model.EventTaskState),
		BacklogPullDetail).Scan(&n); err != nil {
		return false, fmt.Errorf("store: read the pulled tasks of project %q that wait for a run: %w", project, err)
	}
	return n > 0, nil
}

// PullBacklog queues task id in one transaction if it is still in the backlog and says so in its task_state event;
// moved is false for a task that left the backlog, which stays as it is.
func (s *Store) PullBacklog(ctx context.Context, id model.TaskID) (moved bool, err error) {
	err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		if task.State != model.TaskBacklog {
			return nil
		}
		moved = true
		return tx.SetTaskState(ctx, id, model.TaskQueued, BacklogPullDetail)
	})
	if err != nil {
		return false, fmt.Errorf("store: pull task %q from the backlog: %w", id, err)
	}
	return moved, nil
}
