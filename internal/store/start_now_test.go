package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS CH-63
func TestStartNow(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-63_set_lists_the_task_by_project_and_leaving_queued_clears_it", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a", "b")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskStartNow(ctx, "a") })
		for _, p := range []string{project, ""} {
			got, err := s.StartNowTasks(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(map[model.TaskID]bool{"a": true}, got); d != "" {
				t.Errorf("StartNowTasks(%q) (-want +got):\n%s", p, d)
			}
		}
		if got, err := s.StartNowTasks(ctx, "other"); err != nil || len(got) != 0 {
			t.Errorf("StartNowTasks(other) = %v, %v; want none", got, err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "a", model.TaskRunning, "") })
		if got, err := s.StartNowTasks(ctx, ""); err != nil || len(got) != 0 {
			t.Errorf("StartNowTasks after the start = %v, %v; want none", got, err)
		}
	})
	t.Run("CH-63_an_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SetTaskStartNow(ctx, "nope") })
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("SetTaskStartNow = %v, want ErrNotFound", err)
		}
	})
	t.Run("CH-63_a_closed_store_is_an_error_never_an_empty_set", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if got, err := s.StartNowTasks(ctx, ""); err == nil {
			t.Errorf("StartNowTasks on a closed store = %v, nil; want an error", got)
		}
	})
	t.Run("CH-63_an_update_error_is_returned", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a")
		if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER now_fault BEFORE UPDATE OF start_now ON tasks
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SetTaskStartNow(ctx, "a") })
		if err == nil {
			t.Error("SetTaskStartNow = nil, want the store's error")
		}
	})
}
