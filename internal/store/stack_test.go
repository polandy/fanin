package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS CH-78
func TestRunStacks(t *testing.T) {
	const synced, head = "aaa", "bbb"
	want := model.RunStack{RunID: "a2-r1", TaskID: "a2", Project: project, On: "a1", Branch: "feat/1-x", PR: 7,
		Synced: synced, Head: head, Told: head, SentBack: head, Done: synced}
	run := func(n int) model.Run {
		return model.Run{ID: model.RunID("a2-r" + string(rune('0'+n))), TaskID: "a2", Number: n, Token: "t"}
	}
	seed := func(t *testing.T) *Store {
		t.Helper()
		s, _ := newStore(t)
		createTasks(t, s, "a1", "a2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateRun(ctx, run(1)); err != nil {
				return err
			}
			return tx.SetRunStack(ctx, want)
		})
		return s
	}
	nextRun := func(t *testing.T, s *Store) {
		t.Helper()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetRunState(ctx, "a2-r1", model.RunFailed, "gone"); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, run(2)); err != nil {
				return err
			}
			return tx.CarryStack(ctx, run(2))
		})
	}
	active := func(t *testing.T, s *Store, want ...model.RunStack) {
		t.Helper()
		got, err := s.ActiveStacks(t.Context(), project)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("ActiveStacks mismatch (-want +got):\n%s", diff)
		}
	}
	read := func(t *testing.T, s *Store, id model.RunID, want model.RunStack, found bool) {
		t.Helper()
		got, ok, err := s.RunStack(t.Context(), id)
		if err != nil || ok != found {
			t.Fatalf("RunStack(%s) = %v, %v, want found %v", id, ok, err, found)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("RunStack(%s) mismatch (-want +got):\n%s", id, diff)
		}
	}

	t.Run("CH-78_the_stack_of_a_run_is_read_back", func(t *testing.T) {
		s := seed(t)
		active(t, s, want)
		read(t, s, "a2-r1", want, true)
		read(t, s, "a1-r1", model.RunStack{}, false)
	})
	t.Run("CH-78_a_second_set_replaces_the_state", func(t *testing.T) {
		s := seed(t)
		moved := want
		moved.Synced, moved.Head = head, "ccc"
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunStack(ctx, moved) })
		active(t, s, moved)
	})
	t.Run("CH-78_the_next_run_takes_the_stack_over_without_done", func(t *testing.T) {
		s := seed(t)
		nextRun(t, s)
		next := want
		next.RunID, next.Done = "a2-r2", ""
		active(t, s, next)
		read(t, s, "a2-r2", next, true)
	})
	t.Run("CH-78_an_ended_stack_is_neither_active_nor_carried", func(t *testing.T) {
		s := seed(t)
		ended := want
		ended.Ended = model.StackLanded
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunStack(ctx, ended) })
		active(t, s)
		nextRun(t, s)
		active(t, s)
		read(t, s, "a2-r2", model.RunStack{}, false)
		read(t, s, "a2-r1", ended, true)
	})
	t.Run("CH-78_a_done_task_has_no_active_stack", func(t *testing.T) {
		s := seed(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "a2", model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a2", model.TaskDone, "")
		})
		active(t, s)
	})
	t.Run("CH-78_the_stack_survives_a_restart", func(t *testing.T) {
		path, clk := filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0)
		s := openStore(t, path, clk)
		createTasks(t, s, "a1", "a2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateRun(ctx, run(1)); err != nil {
				return err
			}
			return tx.SetRunStack(ctx, want)
		})
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		active(t, openStore(t, path, clk), want)
	})
	t.Run("CH-78_a_canceled_task_has_no_active_stack", func(t *testing.T) {
		s := seed(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "a2", model.TaskCanceled, "")
		})
		active(t, s)
	})
	for name, spoil := range map[string]func(*model.RunStack){
		"CH-78_a_stack_without_a_head_is_refused":      func(r *model.RunStack) { r.Head = "" },
		"CH-78_a_stack_with_an_unknown_end_is_refused": func(r *model.RunStack) { r.Ended = "gone" },
	} {
		t.Run(name, func(t *testing.T) {
			s := seed(t)
			bad := want
			spoil(&bad)
			err := s.Transition(t.Context(), func(ctx context.Context, tx *Tx) error { return tx.SetRunStack(ctx, bad) })
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("SetRunStack = %v, want ErrInvalid", err)
			}
			active(t, s, want)
		})
	}
	t.Run("CH-78_an_unknown_stored_end_is_corrupt", func(t *testing.T) {
		s := seed(t)
		if _, err := s.db.ExecContext(t.Context(), `UPDATE run_stacks SET ended = 'gone'`); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.RunStack(t.Context(), "a2-r1"); !errors.Is(err, ErrCorrupt) {
			t.Errorf("RunStack = %v, want ErrCorrupt", err)
		}
	})
	t.Run("CH-78_a_closed_store_is_an_error", func(t *testing.T) {
		s := seed(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ActiveStacks(t.Context(), project); err == nil {
			t.Error("ActiveStacks = nil, want an error")
		}
		if _, _, err := s.RunStack(t.Context(), "a2-r1"); err == nil {
			t.Error("RunStack = nil, want an error")
		}
	})
}

// see SCENARIOS CH-80
func TestOnlyOpenAfter(t *testing.T) {
	finish := func(id model.TaskID) func(context.Context, *Tx) error {
		return func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, id, model.TaskDone, "")
		}
	}
	replace := func(id, by model.TaskID) func(context.Context, *Tx) error {
		return func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, id, model.TaskCanceled, ""); err != nil {
				return err
			}
			return tx.SetTaskSupersededBy(ctx, id, by)
		}
	}
	end := func(id model.TaskID, to model.TaskState) func(context.Context, *Tx) error {
		return func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, id, to, "")
		}
	}
	cases := []struct {
		name     string
		after    []model.TaskID
		verified []model.TaskID
		seed     func(context.Context, *Tx) error
		want     model.TaskID
	}{
		{name: "CH-80_no_after_task"},
		{name: "CH-80_one_open_after_task", after: []model.TaskID{"a1"}, want: "a1"},
		{name: "CH-80_a_done_one_does_not_count", after: []model.TaskID{"a3", "a1"}, seed: finish("a3"), want: "a1"},
		{name: "CH-80_a_superseded_one_resolves", after: []model.TaskID{"a1"}, seed: replace("a1", "a3"), want: "a3"},
		{name: "CH-80_two_edges_to_one_replacement", after: []model.TaskID{"a1", "a3"}, seed: replace("a1", "a3"), want: "a3"},
		{name: "CH-80_two_open_after_tasks", after: []model.TaskID{"a1", "a3"}},
		{name: "CH-80_no_open_after_task", after: []model.TaskID{"a1"}, seed: finish("a1")},
		{name: "CH-80_a_canceled_one_without_successor", after: []model.TaskID{"a1"}, seed: end("a1", model.TaskCanceled)},
		{name: "CH-80_a_failed_one_without_successor", after: []model.TaskID{"a1"}, seed: end("a1", model.TaskFailed)},
		{name: "CH-80_a_dead_one_beside_an_open_one", after: []model.TaskID{"a1", "a3"}, seed: end("a3", model.TaskCanceled)},
		{name: "CH-80_an_open_one_after_a_dead_one", after: []model.TaskID{"a3", "a1"}, seed: end("a3", model.TaskFailed)},
		{name: "CH-80_a_verified_edge", after: []model.TaskID{"a1"}, verified: []model.TaskID{"a1"}},
		{name: "CH-80_a_verified_second_edge_to_the_same_task", after: []model.TaskID{"a3", "a1"},
			verified: []model.TaskID{"a1"}, seed: replace("a1", "a3")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "a1", "a3")
			if c.seed != nil {
				mustTx(t, s, c.seed)
			}
			task := model.Task{ID: "a2", Project: project, After: c.after, AfterVerified: c.verified}
			on, ok, err := s.OnlyOpenAfter(t.Context(), task)
			if err != nil || on.ID != c.want || ok != (c.want != "") {
				t.Errorf("OnlyOpenAfter = %q, %v, %v, want %q", on.ID, ok, err, c.want)
			}
		})
	}
	t.Run("CH-80_an_unreadable_store_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a1")
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		task := model.Task{ID: "a2", Project: project, After: []model.TaskID{"a1"}}
		if _, ok, err := s.OnlyOpenAfter(t.Context(), task); ok || err == nil {
			t.Errorf("OnlyOpenAfter = %v, %v, want an error", ok, err)
		}
		if free, err := s.AfterFree(t.Context(), task); free || err == nil {
			t.Errorf("AfterFree = %v, %v, want an error", free, err)
		}
	})
}
