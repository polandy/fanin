package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// depID is the task that waits on a chain.
const depID model.TaskID = "dep"

// kill moves task id to state dead (failed or canceled) and points it at by.
func kill(ctx context.Context, tx *Tx, id model.TaskID, dead model.TaskState, by model.TaskID) error {
	if dead == model.TaskFailed {
		if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
			return err
		}
	}
	if err := tx.SetTaskState(ctx, id, dead, ""); err != nil {
		return err
	}
	return tx.SetTaskSupersededBy(ctx, id, by)
}

// readyIDs lists the IDs Ready returns for project.
func readyIDs(t *testing.T, s *Store) []model.TaskID {
	t.Helper()
	got, err := s.Ready(context.Background(), project)
	if err != nil {
		t.Fatalf("Ready: %v", err)
	}
	var ids []model.TaskID
	for _, tk := range got {
		ids = append(ids, tk.ID)
	}
	return ids
}

func TestResolveAfter(t *testing.T) {
	t.Run("CH-17_a_chain_old_mid_new_resolves_to_new_and_frees_the_dependent_once_new_is_done", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, tk := range []model.Task{task("old"), task("mid"), task("new"),
				{ID: depID, Project: project, Title: string(depID), Shape: model.ShapePR, After: []model.TaskID{"old"}}} {
				if err := tx.CreateTask(ctx, tk); err != nil {
					return err
				}
			}
			if err := kill(ctx, tx, "old", model.TaskCanceled, "mid"); err != nil {
				return err
			}
			return kill(ctx, tx, "mid", model.TaskFailed, "new")
		})
		got, err := s.ResolveAfter(ctx, "old")
		if err != nil || got != "new" {
			t.Fatalf("ResolveAfter(old) = %q, %v; want new", got, err)
		}
		if ids := readyIDs(t, s); slices.Contains(ids, depID) {
			t.Errorf("ready = %v; dep waits on the open end of its chain", ids)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge, model.TaskDone} {
				if err := tx.SetTaskState(ctx, "new", st, ""); err != nil {
					return err
				}
			}
			return nil
		})
		if ids := readyIDs(t, s); !slices.Contains(ids, depID) {
			t.Errorf("ready = %v; want dep once the chain ends in a done task", ids)
		}
	})
	t.Run("CH-17_a_live_task_is_its_own_end", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a")
		if got, err := s.ResolveAfter(context.Background(), "a"); err != nil || got != "a" {
			t.Errorf("ResolveAfter(a) = %q, %v; want a", got, err)
		}
	})
	t.Run("CH-17_a_cycle_is_an_error_never_a_guess", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, tk := range []model.Task{task("a"), task("b"),
				{ID: depID, Project: project, Title: string(depID), Shape: model.ShapePR, After: []model.TaskID{"a"}}} {
				if err := tx.CreateTask(ctx, tk); err != nil {
					return err
				}
			}
			if err := kill(ctx, tx, "a", model.TaskCanceled, "b"); err != nil {
				return err
			}
			return kill(ctx, tx, "b", model.TaskCanceled, "a")
		})
		if _, err := s.ResolveAfter(ctx, "a"); !errors.Is(err, model.ErrSupersedeCycle) {
			t.Errorf("ResolveAfter(a) err = %v, want %v", err, model.ErrSupersedeCycle)
		}
		if _, err := s.Ready(ctx, project); !errors.Is(err, model.ErrSupersedeCycle) {
			t.Errorf("Ready err = %v, want %v", err, model.ErrSupersedeCycle)
		}
	})
	t.Run("CH-17_more_hops_than_the_limit_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		id := func(i int) model.TaskID { return model.TaskID(fmt.Sprintf("c%d", i)) }
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for i := 0; i <= model.MaxSupersedeHops+1; i++ {
				if err := tx.CreateTask(ctx, task(string(id(i)))); err != nil {
					return err
				}
			}
			for i := 0; i <= model.MaxSupersedeHops; i++ {
				if err := kill(ctx, tx, id(i), model.TaskCanceled, id(i+1)); err != nil {
					return err
				}
			}
			return nil
		})
		if got, err := s.ResolveAfter(ctx, id(1)); err != nil || got != id(model.MaxSupersedeHops+1) {
			t.Errorf("ResolveAfter(%s) = %q, %v; want the end after exactly %d hops", id(1), got, err,
				model.MaxSupersedeHops)
		}
		if _, err := s.ResolveAfter(ctx, id(0)); !errors.Is(err, model.ErrSupersedeTooLong) {
			t.Errorf("ResolveAfter(%s) err = %v, want %v", id(0), err, model.ErrSupersedeTooLong)
		}
	})
	t.Run("CH-17_an_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.ResolveAfter(context.Background(), "nope"); !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v, want %v", err, ErrNotFound)
		}
	})
}

func TestSupersedeWrites(t *testing.T) {
	t.Run("CH-17_the_transaction_resolves_the_chain_it_just_wrote", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "old", "new")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := kill(ctx, tx, "old", model.TaskCanceled, "new"); err != nil {
				return err
			}
			end, err := tx.ResolveAfter(ctx, "old")
			if err != nil || end.ID != "new" || end.State != model.TaskQueued {
				t.Errorf("Tx.ResolveAfter(old) = %s %s, %v; want the queued new", end.ID, end.State, err)
			}
			return nil
		})
	})
	t.Run("OA-48_superseding_an_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "new")
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskSupersededBy(ctx, "nope", "new")
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v, want %v", err, ErrNotFound)
		}
	})
	t.Run("CH-17_a_wait_on_a_task_of_another_project_resolves_through_the_store", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			other := task("far")
			other.Project = "proj-b"
			if err := tx.CreateTask(ctx, other); err != nil {
				return err
			}
			return tx.CreateTask(ctx, model.Task{ID: depID, Project: project, Title: string(depID), Shape: model.ShapePR,
				After: []model.TaskID{"far"}})
		})
		if ids := readyIDs(t, s); slices.Contains(ids, depID) {
			t.Errorf("ready = %v; dep waits on the queued far", ids)
		}
	})
}
