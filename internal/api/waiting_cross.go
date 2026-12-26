package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// crossWaits is what the waits on other projects add to the facts of a snapshot: per waiting project the after tasks
// of other projects, and done and hooks widened by the ends of the waits.
type crossWaits struct {
	foreign map[string]map[model.TaskID]model.ForeignTask
	done    map[model.TaskID]bool
	hooks   map[model.TaskID]model.HookOutcome
}

// crossWaits fills model.WaitInput.Foreign the way the scheduler does (SCENARIOS XP-19); an unreadable task or hook
// outcome is an error, never a state.
func (s *Server) crossWaits(ctx context.Context, f waitFacts, asked map[model.TaskID]bool) (crossWaits, error) {
	out := crossWaits{foreign: map[string]map[model.TaskID]model.ForeignTask{}, done: maps.Clone(f.done),
		hooks: maps.Clone(f.hooks)}
	if out.done == nil {
		out.done = map[model.TaskID]bool{}
	}
	if out.hooks == nil {
		out.hooks = map[model.TaskID]model.HookOutcome{}
	}
	src := s.foreignSource(ctx, f, asked)
	for _, t := range f.tasks {
		if t.State != model.TaskQueued {
			continue
		}
		for _, dep := range t.After {
			if err := out.add(t, dep, src); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// add records what after ID dep of queued task t brings from another project; a dep inside t's project adds nothing.
func (w *crossWaits) add(t model.Task, dep model.TaskID, src model.ForeignSource) error {
	end, err := src.End(dep)
	if unresolved(err) {
		return nil // the task's after_error or its old reason already says so
	}
	if err != nil {
		return fmt.Errorf("read task %s, which %s waits for: %w", dep, t.ID, err)
	}
	if end.Project == t.Project {
		return nil
	}
	// An endless chain behind end leaves it in the queue: it must not fail every project's snapshot.
	foreign, err := model.NewForeignTask(end, src)
	if err != nil && !unresolved(err) {
		return err
	}
	if end.State == model.TaskDone {
		w.done[dep] = true
		if t.NeedsVerified(dep) {
			if foreign.Hook, err = src.Hook(end.ID); err != nil {
				return err
			}
			w.hooks[dep] = foreign.Hook
		}
	}
	// Another waiter's verified level may have set the hook; a plain one must not drop it.
	foreign.Hook = cmp.Or(foreign.Hook, w.foreign[t.Project][dep].Hook)
	if w.foreign[t.Project] == nil {
		w.foreign[t.Project] = map[model.TaskID]model.ForeignTask{}
	}
	w.foreign[t.Project][dep] = foreign
	return nil
}

// unresolved is true for a wait whose chain has no end: a missing task, a loop or a chain that is too long.
func unresolved(err error) bool {
	return errors.Is(err, store.ErrNotFound) || errors.Is(err, model.ErrSupersedeCycle) ||
		errors.Is(err, model.ErrSupersedeTooLong)
}

// foreignSource is what model.NewForeignTask reads: the snapshot's facts, and the store only for a task or a hook
// outcome the snapshot does not hold.
func (s *Server) foreignSource(ctx context.Context, f waitFacts, asked map[model.TaskID]bool) model.ForeignSource {
	known := make(map[model.TaskID]model.Task, len(f.tasks)+len(f.doneTasks))
	for _, t := range slices.Concat(f.doneTasks, f.tasks) {
		known[t.ID] = t
	}
	ref := func(id model.TaskID) (model.Task, error) {
		if t, ok := known[id]; ok {
			return t, nil
		}
		t, err := s.Source().TaskRef(ctx, id)
		if err == nil {
			known[id] = t
		}
		return t, err
	}
	return model.ForeignSource{Asked: asked,
		Pause: func(project string) (time.Time, bool) {
			i := slices.IndexFunc(f.pauses, func(p store.Pause) bool { return p.Project == project })
			if i < 0 {
				return time.Time{}, false
			}
			return f.pauses[i].ResumeAt, true
		},
		MergesStopped: func(t model.Task) (bool, error) { return mergeHeld(f.holds, t.Project, t.ID, t.PR), nil },
		End:           func(id model.TaskID) (model.Task, error) { return model.ResolveAfter(id, ref) },
		Hook: func(id model.TaskID) (model.HookOutcome, error) {
			if out, ok := f.hooks[id]; ok {
				return out, nil
			}
			read, err := s.hookOutcomes(ctx, []model.TaskID{id})
			if err != nil {
				return "", err
			}
			return read[id], nil
		},
	}
}
