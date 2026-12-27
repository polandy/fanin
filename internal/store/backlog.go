package store

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// BacklogPullDetail is the task_state detail of a backlog task fanin queued for a free slot (SCENARIOS CH-123).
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
	return milestoneOpen(ctx, s.db, project)
}

// milestoneOpen is MilestoneOpen over q.
func milestoneOpen(ctx context.Context, q querier, project string) (bool, error) {
	args := []any{project}
	for _, st := range model.OpenMilestoneStates {
		args = append(args, string(st))
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM milestones WHERE project = ? AND state IN (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(model.OpenMilestoneStates)), ", ")+`)`, args...).Scan(&n); err != nil {
		return false, fmt.Errorf("store: read the open milestone of project %q: %w", project, err)
	}
	return n > 0, nil
}

// pullNotWaiting lists the states in which a pulled task holds no further pull: parked again, holding a slot, closed.
var pullNotWaiting = []model.TaskState{model.TaskBacklog, model.TaskRunning, model.TaskDone, model.TaskCanceled}

// PulledWaiting reports whether a task of project that PullBacklog queued still waits for its first start: it is in
// a state outside pullNotWaiting, paused and needs_owner too, and no run of it worked since its newest pull
// (SCENARIOS CH-123).
func (s *Store) PulledWaiting(ctx context.Context, project string) (bool, error) {
	args := []any{string(model.EventTaskState), BacklogPullDetail, project}
	for _, st := range pullNotWaiting {
		args = append(args, string(st))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, (SELECT MAX(e.seq) FROM events e WHERE e.task_id = t.id
		AND e.type_id = `+typeID+` AND e.detail = ?)
		FROM tasks t WHERE t.project = ? AND t.state NOT IN (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(pullNotWaiting)), ", ")+`)
		AND EXISTS (SELECT 1 FROM events e WHERE e.task_id = t.id AND e.type_id = `+typeID+` AND e.detail = ?)
		ORDER BY t.id`, append(args, string(model.EventTaskState), BacklogPullDetail)...)
	if err != nil {
		return false, fmt.Errorf("store: read the pulled tasks of project %q that wait for a start: %w", project, err)
	}
	type pulledTask struct {
		id  model.TaskID
		seq int64
	}
	pulled, err := scanAll(rows, func(r scanner) (pulledTask, error) {
		var p pulledTask
		err := r.Scan(&p.id, &p.seq)
		return p, err
	})
	if err != nil {
		return false, fmt.Errorf("store: read the pulled tasks of project %q that wait for a start: %w", project, err)
	}
	for _, p := range pulled {
		states, err := s.TaskEventsOfType(ctx, p.id, model.EventRunState)
		if err != nil {
			return false, err
		}
		worked := func(e model.Event) bool {
			return e.Seq > p.seq && e.Attrs[model.AttrRunState] == string(model.RunWorking)
		}
		if !slices.ContainsFunc(states, worked) {
			return true, nil
		}
	}
	return false, nil
}

// PullBacklog queues task id in one transaction and says so in its task_state event, if the task is still in the
// backlog, pulls accepts the row read there and its project has no open milestone; moved is false otherwise and
// the task stays as it is (SCENARIOS CH-123).
func (s *Store) PullBacklog(ctx context.Context, id model.TaskID, pulls func(model.Task) bool) (moved bool, err error) {
	err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		if task.State != model.TaskBacklog || !pulls(task) {
			return nil
		}
		if open, err := milestoneOpen(ctx, tx.tx, task.Project); err != nil || open {
			return err
		}
		moved = true
		return tx.SetTaskState(ctx, id, model.TaskQueued, BacklogPullDetail)
	})
	if err != nil {
		return false, fmt.Errorf("store: pull task %q from the backlog: %w", id, err)
	}
	return moved, nil
}
