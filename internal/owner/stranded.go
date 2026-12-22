package owner

import (
	"context"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// deadIDs lists the stranded waits for an error message, or "none".
func deadIDs(dead []stranded) string {
	if len(dead) == 0 {
		return "none"
	}
	ids := make([]string, 0, len(dead))
	for _, d := range dead {
		ids = append(ids, string(d.wait))
	}
	return strings.Join(ids, ", ")
}

// stranded is a wait of a task whose superseded_by chain ends in a failed or canceled task.
type stranded struct {
	wait model.TaskID
	end  model.Task
}

// strandedOn returns the waits of task whose chain ends in a failed or canceled task (see SCENARIOS CH-17).
func strandedOn(ctx context.Context, tx *store.Tx, task model.Task) ([]stranded, error) {
	var out []stranded
	for _, a := range task.After {
		t, err := tx.ResolveAfter(ctx, a)
		if err != nil {
			return nil, err
		}
		if t.State == model.TaskFailed || t.State == model.TaskCanceled {
			out = append(out, stranded{wait: a, end: t})
		}
	}
	return out, nil
}

// sourceWait returns the wait of follow-up task on its source and where its chain ends; ok is false unless it is
// the only wait of task that is not done.
func sourceWait(ctx context.Context, tx *store.Tx, task model.Task) (wait model.TaskID, end model.Task, ok bool,
	err error) {
	open := 0
	for _, a := range task.After {
		t, err := tx.ResolveAfter(ctx, a)
		if err != nil {
			return "", model.Task{}, false, err
		}
		if t.State == model.TaskDone {
			continue
		}
		open++
		if store.FollowUpOf(task, a) {
			wait, end = a, t
		}
	}
	return wait, end, open == 1 && wait != "", nil
}

// followsOnly reports whether task is a follow-up that waits on nothing but its source id, so it never gets stuck
// on it (see SCENARIOS OC-72).
func followsOnly(ctx context.Context, tx *store.Tx, task model.Task, id model.TaskID) (bool, error) {
	_, end, ok, err := sourceWait(ctx, tx, task)
	return ok && end.ID == id, err
}

// dependents returns the queued tasks of task's project with a wait whose chain ends in task.
func dependents(ctx context.Context, tx *store.Tx, task model.Task) ([]model.Task, error) {
	all, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return nil, err
	}
	var out []model.Task
	for _, t := range all {
		if t.State != model.TaskQueued {
			continue
		}
		for _, a := range t.After {
			end, err := tx.ResolveAfter(ctx, a)
			if err != nil {
				return nil, err
			}
			if end.ID == task.ID {
				out = append(out, t)
				break
			}
		}
	}
	return out, nil
}

// stuckDependents are the dependents of task that stay stuck on it once it failed.
func stuckDependents(ctx context.Context, tx *store.Tx, task model.Task) ([]model.Task, error) {
	deps, err := dependents(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	var out []model.Task
	for _, d := range deps {
		released, err := followsOnly(ctx, tx, d, task.ID)
		if err != nil {
			return nil, err
		}
		if !released {
			out = append(out, d)
		}
	}
	return out, nil
}

// openWaiters counts the open tasks of task's project that wait on task, directly or through another waiter.
func openWaiters(ctx context.Context, tx *store.Tx, task model.Task) (int, error) {
	all, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return 0, err
	}
	waitersOf := make(map[model.TaskID][]model.TaskID)
	for _, t := range all {
		if t.State.Terminal() {
			continue
		}
		released, err := followsOnly(ctx, tx, t, task.ID)
		if err != nil {
			return 0, err
		}
		if released {
			continue
		}
		for _, a := range t.After {
			end, err := tx.ResolveAfter(ctx, a)
			if err != nil {
				return 0, err
			}
			waitersOf[end.ID] = append(waitersOf[end.ID], t.ID)
		}
	}
	seen := map[model.TaskID]bool{task.ID: true}
	for next := []model.TaskID{task.ID}; len(next) > 0; next = next[1:] {
		for _, w := range waitersOf[next[0]] {
			if !seen[w] {
				seen[w] = true
				next = append(next, w)
			}
		}
	}
	return len(seen) - 1, nil
}
