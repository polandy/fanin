package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// TestTaskModelLevel covers SCENARIOS MC-9: a task's ladder level is stored with its ladder model, survives a reopen
// and never goes down.
func TestTaskModelLevel(t *testing.T) {
	ctx := context.Background()
	raise := func(t *testing.T, s *Store, id model.TaskID, level int, mdl string) bool {
		t.Helper()
		var raised bool
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			raised, err = tx.RaiseTaskModelLevel(ctx, id, level, mdl)
			return err
		})
		return raised
	}
	t.Run("MC-9_a_raise_survives_a_reopen", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		s := openStore(t, path, clk)
		createTasks(t, s, "t1")
		if !raise(t, s, "t1", 2, usageModelB) {
			t.Fatal("raise to 2 = false, want true")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := Open(ctx, path, clk)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		closeOnCleanup(t, s)
		got, err := s.Task(ctx, "t1")
		if err != nil || got.ModelLevel != 2 || got.ChosenModel != usageModelB || got.ModelRule != model.LadderRule(2) {
			t.Errorf("task = level %d, %q by %q (%v); want level 2, opus by ladder:2", got.ModelLevel,
				got.ChosenModel, got.ModelRule, err)
		}
		tasks, err := s.ProjectTasks(ctx, project)
		if err != nil || len(tasks) != 1 || tasks[0].ModelLevel != 2 {
			t.Errorf("ProjectTasks = %+v (%v), want t1 at level 2", tasks, err)
		}
	})
	t.Run("MC-9_the_level_never_goes_down", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		raise(t, s, "t1", 2, usageModelB)
		for _, level := range []int{1, 2} {
			if raise(t, s, "t1", level, "sonnet") {
				t.Errorf("raise to %d at level 2 = true, want false", level)
			}
		}
		if got, err := s.Task(ctx, "t1"); err != nil || got.ModelLevel != 2 || got.ChosenModel != usageModelB {
			t.Errorf("task = level %d on %q (%v), want level 2 on opus", got.ModelLevel, got.ChosenModel, err)
		}
	})
	t.Run("MC-9_an_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.RaiseTaskModelLevel(ctx, "nope", 1, "sonnet")
			return err
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("RaiseTaskModelLevel = %v, want ErrNotFound", err)
		}
	})
}
