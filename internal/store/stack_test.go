package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// stackRun creates run n of task id.
func stackRun(ctx context.Context, tx *Tx, id model.TaskID, n int) (model.RunID, error) {
	run := model.RunID(string(id) + "-r" + string(rune('0'+n)))
	return run, tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: n, Token: "t"})
}

// see SCENARIOS CH-88
func TestRunStacks(t *testing.T) {
	want := model.RunStack{RunID: "a2-r1", TaskID: "a2", Project: project, On: "a1", Branch: "feat/1-x", PR: 7,
		Synced: "aaa", Head: "aaa"}
	seed := func(t *testing.T) *Store {
		t.Helper()
		s, _ := newStore(t)
		createTasks(t, s, "a1", "a2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if _, err := stackRun(ctx, tx, "a2", 1); err != nil {
				return err
			}
			return tx.SetRunStack(ctx, want)
		})
		return s
	}

	t.Run("CH-88_the_stack_of_a_run_is_read_back", func(t *testing.T) {
		s := seed(t)
		got, err := s.ActiveStacks(t.Context(), project)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]model.RunStack{want}, got); diff != "" {
			t.Errorf("stacks mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("CH-88_a_fresh_run_of_the_task_takes_the_stack_over", func(t *testing.T) {
		s := seed(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetRunState(ctx, "a2-r1", model.RunFailed, "gone"); err != nil {
				return err
			}
			if _, err := stackRun(ctx, tx, "a2", 2); err != nil {
				return err
			}
			return tx.CarryStack(ctx, model.Run{ID: "a2-r2", TaskID: "a2", Number: 2})
		})
		got, err := s.ActiveStacks(t.Context(), project)
		if err != nil {
			t.Fatal(err)
		}
		next := want
		next.RunID = "a2-r2"
		if diff := cmp.Diff([]model.RunStack{next}, got); diff != "" {
			t.Errorf("stacks mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("CH-88_an_ended_stack_is_not_active", func(t *testing.T) {
		s := seed(t)
		ended := want
		ended.Ended = model.StackLanded
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunStack(ctx, ended) })
		got, err := s.ActiveStacks(t.Context(), project)
		if err != nil || len(got) != 0 {
			t.Errorf("ActiveStacks = %v, %v, want none", got, err)
		}
	})

	t.Run("CH-88_a_stack_without_a_synced_head_is_refused", func(t *testing.T) {
		s := seed(t)
		bad := want
		bad.Synced = ""
		err := s.Transition(t.Context(), func(ctx context.Context, tx *Tx) error { return tx.SetRunStack(ctx, bad) })
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("SetRunStack = %v, want ErrInvalid", err)
		}
	})
}

// see SCENARIOS CH-78, CH-79
func TestOnlyOpenAfter(t *testing.T) {
	cases := []struct {
		name  string
		after []model.TaskID
		seed  func(ctx context.Context, tx *Tx) error
		want  model.TaskID
	}{
		{"CH-79_no_after_task", nil, nil, ""},
		{"CH-78_one_open_after_task", []model.TaskID{"a1"}, nil, "a1"},
		{"CH-79_two_open_after_tasks", []model.TaskID{"a1", "a3"}, nil, ""},
		{"CH-78_a_done_one_does_not_count", []model.TaskID{"a3", "a1"}, func(ctx context.Context, tx *Tx) error {
			for _, to := range []model.TaskState{model.TaskRunning, model.TaskDone} {
				if err := tx.SetTaskState(ctx, "a3", to, ""); err != nil {
					return err
				}
			}
			return nil
		}, "a1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "a1", "a3")
			if c.seed != nil {
				mustTx(t, s, c.seed)
			}
			on, ok, err := s.OnlyOpenAfter(t.Context(), model.Task{ID: "a2", Project: project, After: c.after})
			if err != nil || on.ID != c.want || ok != (c.want != "") {
				t.Errorf("OnlyOpenAfter = %q, %v, %v, want %q", on.ID, ok, err, c.want)
			}
		})
	}
	t.Run("CH-79_a_verified_edge_never_stacks", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a1")
		task := model.Task{ID: "a2", Project: project, After: []model.TaskID{"a1"}, AfterVerified: []model.TaskID{"a1"}}
		if on, ok, err := s.OnlyOpenAfter(t.Context(), task); ok || err != nil {
			t.Errorf("OnlyOpenAfter = %q, %v, %v, want none", on.ID, ok, err)
		}
	})
	t.Run("CH-79_an_unknown_after_task_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if _, ok, err := s.OnlyOpenAfter(t.Context(), model.Task{ID: "a2", After: []model.TaskID{"gone"}}); ok || err == nil {
			t.Errorf("OnlyOpenAfter = %v, %v, want an error", ok, err)
		}
	})
}

// see SCENARIOS CH-89
func TestStacksOf(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "a1", "a2")
	st := model.RunStack{RunID: "a2-r1", TaskID: "a2", Project: project, On: "a1", Branch: "feat/1-x", PR: 7,
		Synced: "aaa", Head: "aaa"}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if _, err := stackRun(ctx, tx, "a2", 1); err != nil {
			return err
		}
		return tx.SetRunStack(ctx, st)
	})
	t.Run("CH-89_the_asked_tasks_only", func(t *testing.T) {
		got, err := s.StacksOf(t.Context(), []model.TaskID{"a2"})
		if diff := cmp.Diff(map[model.TaskID]model.RunStack{"a2": st}, got); err != nil || diff != "" {
			t.Errorf("StacksOf = %v (-want +got):\n%s", err, diff)
		}
		if got, err := s.StacksOf(t.Context(), []model.TaskID{"a1"}); err != nil || len(got) != 0 {
			t.Errorf("StacksOf(a1) = %v, %v, want none", got, err)
		}
	})
	t.Run("CH-89_a_closed_store_is_an_error", func(t *testing.T) {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.StacksOf(t.Context(), []model.TaskID{"a2"}); err == nil {
			t.Error("StacksOf = nil, want an error")
		}
		if _, _, err := s.RunStack(t.Context(), "a2-r1"); err == nil {
			t.Error("RunStack = nil, want an error")
		}
		if _, err := s.ActiveStacks(t.Context(), project); err == nil {
			t.Error("ActiveStacks = nil, want an error")
		}
	})
}
