package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestIntakeWarnings: a task's warnings are stored with it and read back; unreadable ones are corrupt
// (SCENARIOS IN-14).
func TestIntakeWarnings(t *testing.T) {
	newTask := func(ws []model.IntakeWarning) model.Task {
		return model.Task{ID: "w1", Project: project, Title: "w1", Prompt: "p", Shape: model.ShapePR,
			State: model.TaskQueued, OwnerTask: true, Warnings: ws}
	}
	t.Run("IN-14_warnings_round_trip", func(t *testing.T) {
		s, _ := newStore(t)
		want := []model.IntakeWarning{{Code: "no_tests", Message: "name the tests"}}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, newTask(want)) })
		got, err := s.Task(context.Background(), "w1")
		if err != nil {
			t.Fatalf("Task: %v", err)
		}
		if d := cmp.Diff(want, got.Warnings); d != "" {
			t.Errorf("IN-14 warnings (-want +got):\n%s", d)
		}
	})
	t.Run("IN-14_no_warnings_read_back_as_none", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, newTask(nil)) })
		got, err := s.Task(context.Background(), "w1")
		if err != nil || got.Warnings != nil {
			t.Errorf("Task = %v, %v; want nil warnings", got.Warnings, err)
		}
	})
	t.Run("IN-14_unreadable_warnings_are_corrupt", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, newTask(nil)) })
		if _, err := s.db.Exec(`UPDATE tasks SET intake_warnings = 'x'`); err != nil {
			t.Fatalf("corrupt warnings: %v", err)
		}
		if _, err := s.Task(context.Background(), "w1"); !errors.Is(err, ErrCorrupt) {
			t.Errorf("Task error = %v, want ErrCorrupt", err)
		}
	})
}
