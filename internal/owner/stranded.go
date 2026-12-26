package owner

import (
	"cmp"
	"context"
	"fmt"
	"slices"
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

// waitersByEnd reads who waits for whom in every project: the open tasks with a wait, under the task its chain ends in.
func waitersByEnd(ctx context.Context, tx *store.Tx) (map[model.TaskID][]model.TaskID, error) {
	g, err := tx.OpenWaits(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[model.TaskID][]model.TaskID, len(g.Waits))
	for id, after := range g.Waits {
		for _, a := range after {
			end, err := tx.ResolveAfter(ctx, a)
			if err != nil {
				return nil, fmt.Errorf("wait of task %q on %q: %w", id, a, err)
			}
			if !slices.Contains(out[end.ID], id) {
				out[end.ID] = append(out[end.ID], id)
			}
		}
	}
	return out, nil
}

// dependents returns the queued tasks of any project with a wait whose chain ends in task, oldest first (SCENARIOS
// XP-40 to XP-44).
func dependents(ctx context.Context, tx *store.Tx, task model.Task) ([]model.Task, error) {
	waiters, err := waitersByEnd(ctx, tx)
	if err != nil {
		return nil, err
	}
	return queuedOf(ctx, tx, waiters[task.ID])
}

// queuedOf loads ids and returns the queued ones, oldest first.
func queuedOf(ctx context.Context, tx *store.Tx, ids []model.TaskID) ([]model.Task, error) {
	var out []model.Task
	for _, id := range ids {
		t, err := tx.Task(ctx, id)
		if err != nil {
			return nil, err
		}
		if t.State == model.TaskQueued {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b model.Task) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// openWaiters counts the open tasks of any project that wait on task, directly or through another waiter.
func openWaiters(ctx context.Context, tx *store.Tx, task model.Task) (int, error) {
	waiters, err := waitersByEnd(ctx, tx)
	if err != nil {
		return 0, err
	}
	seen := map[model.TaskID]bool{task.ID: true}
	for next := []model.TaskID{task.ID}; len(next) > 0; next = next[1:] {
		for _, w := range waiters[next[0]] {
			if !seen[w] {
				seen[w] = true
				next = append(next, w)
			}
		}
	}
	return len(seen) - 1, nil
}

// cascaded returns the queued tasks a cascade cancels with deps: deps and, level by level, what waits on them.
func cascaded(ctx context.Context, tx *store.Tx, deps []model.Task) ([]model.Task, error) {
	waiters, err := waitersByEnd(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(deps)
	for i := 0; i < len(out); i++ {
		next, err := queuedOf(ctx, tx, waiters[out[i].ID])
		if err != nil {
			return nil, err
		}
		for _, t := range next {
			if !slices.ContainsFunc(out, func(o model.Task) bool { return o.ID == t.ID }) {
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// checkCircle refuses by as the replacement of old when by would then wait on itself over the waits of all projects;
// a circle that only lies behind by was there before and refuses nothing (SCENARIOS XP-46, XP-46a, XP-46c).
func checkCircle(ctx context.Context, tx *store.Tx, old, by model.TaskID) error {
	g, err := tx.OpenWaits(ctx)
	if err != nil {
		return err
	}
	end, err := tx.ResolveAfter(ctx, by)
	if err != nil {
		return err
	}
	if path := g.With(model.Replace{Old: old, New: by}).Circle(by); len(path) > 0 && path[0] == end.ID {
		return fmt.Errorf("%w: replacement %q would close a wait cycle: %s; name a task that does not wait on %s, or remove "+
			"one of these waits", ErrBadReplacement, by, joinIDs(path, " -> "), old)
	}
	return nil
}
