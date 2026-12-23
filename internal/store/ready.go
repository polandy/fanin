package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// Ready returns the queued tasks of a project whose After tasks are all done, oldest first. A failed or canceled
// After task stands for the end of its superseded_by chain; a chain without an end fails Ready. A task that is not
// done holds back only the tasks that name it; a duplicate of an open lane task is never ready (see SCENARIOS CH-2,
// CH-17, CH-39).
func (s *Store) Ready(ctx context.Context, project string) ([]model.Task, error) {
	tasks, err := s.ProjectTasks(ctx, project)
	if err != nil {
		return nil, err
	}
	return s.ReadyOf(ctx, tasks)
}

// ReadyOf is Ready over tasks a caller already read as one project's tasks.
func (s *Store) ReadyOf(ctx context.Context, tasks []model.Task) ([]model.Task, error) {
	byID := make(map[model.TaskID]model.Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	lookup := func(id model.TaskID) (model.Task, error) {
		if t, ok := byID[id]; ok {
			return t, nil
		}
		return s.TaskRef(ctx, id)
	}
	var ready []model.Task
	for _, t := range tasks {
		if t.State != model.TaskQueued || t.DuplicateOf != "" {
			continue
		}
		free, err := s.edgesFree(ctx, t, lookup)
		if err != nil {
			return nil, err
		}
		if free {
			ready = append(ready, t)
		}
	}
	return ready, nil
}

// AfterFree reports whether every after edge of t is met.
func (s *Store) AfterFree(ctx context.Context, t model.Task) (bool, error) {
	return s.edgesFree(ctx, t, func(id model.TaskID) (model.Task, error) { return s.TaskRef(ctx, id) })
}

// OnlyOpenAfter returns the one task t still waits on, resolved through superseded_by; ok is false when it waits on
// none, on several, on a verified edge or on a canceled or failed task (SCENARIOS CH-80).
func (s *Store) OnlyOpenAfter(ctx context.Context, t model.Task) (on model.Task, ok bool, err error) {
	for _, dep := range t.After {
		one := t
		one.After = []model.TaskID{dep}
		free, err := s.AfterFree(ctx, one)
		if err != nil {
			return model.Task{}, false, err
		}
		if free {
			continue
		}
		id, err := s.ResolveAfter(ctx, dep)
		if err != nil {
			return model.Task{}, false, fmt.Errorf("store: resolve wait %s of task %s: %w", dep, t.ID, err)
		}
		if t.NeedsVerified(dep) || (on.ID != "" && on.ID != id) {
			return model.Task{}, false, nil
		}
		if on, err = s.Task(ctx, id); err != nil {
			return model.Task{}, false, err
		}
		if on.State == model.TaskCanceled || on.State == model.TaskFailed {
			return model.Task{}, false, nil
		}
	}
	return on, on.ID != "", nil
}

// ResolveAfter returns the end of the superseded_by chain from task id (see SCENARIOS CH-17).
func (s *Store) ResolveAfter(ctx context.Context, id model.TaskID) (model.TaskID, error) {
	end, err := model.ResolveAfter(id, func(id model.TaskID) (model.Task, error) { return s.TaskRef(ctx, id) })
	return end.ID, err
}

// ResolveAfter returns the end of the superseded_by chain from task id inside the transaction (CH-17).
func (t *Tx) ResolveAfter(ctx context.Context, id model.TaskID) (model.Task, error) {
	return model.ResolveAfter(id, func(id model.TaskID) (model.Task, error) { return t.TaskRef(ctx, id) })
}

// NextTaskID returns the first unused "<project>-<n>" ID, counting from the project's live and archived tasks; an
// archived task's id is never handed out again (SCENARIOS OB-43).
func (t *Tx) NextTaskID(ctx context.Context, project string) (model.TaskID, error) {
	var n int
	if err := t.tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM tasks WHERE project = ?1) +
		(SELECT COUNT(*) FROM task_tombstones WHERE project = ?1)`, project).Scan(&n); err != nil {
		return "", fmt.Errorf("store: count tasks of project %q: %w", project, err)
	}
	for {
		n++
		id := model.TaskID(fmt.Sprintf("%s-%d", project, n))
		if _, err := readTaskRef(ctx, t.tx, id); err != nil {
			if errors.Is(err, ErrNotFound) {
				return id, nil
			}
			return "", err
		}
	}
}

// edgesFree reports whether every after edge of t is met: the end of its chain is done and, at the verified level, its
// post-merge hook passed (SCENARIOS CH-65, CH-66).
func (s *Store) edgesFree(ctx context.Context, t model.Task, lookup func(model.TaskID) (model.Task, error)) (bool, error) {
	free := true
	for _, dep := range t.After {
		end, err := model.ResolveAfter(dep, lookup)
		if err != nil {
			return false, fmt.Errorf("store: resolve wait %s of task %s: %w", dep, t.ID, err)
		}
		if end.State != model.TaskDone {
			free = false
			continue
		}
		if !t.NeedsVerified(dep) {
			continue
		}
		hooks, err := s.HookOutcomesOf(ctx, []model.TaskID{end.ID})
		if err != nil {
			return false, err
		}
		free = free && hooks[end.ID] == model.HookPassed
	}
	return free, nil
}
