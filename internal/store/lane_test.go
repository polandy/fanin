package store

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS CH-64, CH-66: a task's lane is stored at create, read by every task read and re-set by SetTaskLane.
func TestTaskLane(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	ui := task("t1")
	ui.Lane = "ui"
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, ui); err != nil {
			return err
		}
		return tx.CreateTask(ctx, task("t2"))
	})
	read := func(id model.TaskID) string {
		t.Helper()
		got, err := s.Task(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return got.Lane
	}
	if read("t1") != "ui" || read("t2") != "" {
		t.Errorf("lanes = %q, %q, want ui and none", read("t1"), read("t2"))
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskLane(ctx, "t2", "backend") })
	open, err := s.OpenTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.ProjectTasks(ctx, ui.Project)
	if err != nil {
		t.Fatal(err)
	}
	for _, ts := range [][]model.Task{open, project} {
		if len(ts) != 2 || ts[0].Lane != "ui" || ts[1].Lane != "backend" {
			t.Errorf("tasks = %+v, want t1 in ui and t2 in backend", ts)
		}
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if lane, err := tx.TaskLane(ctx, "t2"); err != nil || lane != "backend" {
			t.Errorf("TaskLane = %q %v, want backend", lane, err)
		}
		return nil
	})
	t.Run("CH-66_an_unknown_task", func(t *testing.T) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if _, err := tx.TaskLane(ctx, "nope"); err == nil {
				t.Error("TaskLane(nope) = nil error, want not found")
			}
			if err := tx.SetTaskLane(ctx, "nope", "ui"); err == nil {
				t.Error("SetTaskLane(nope) = nil error, want not found")
			}
			return nil
		})
		if _, err := s.Task(ctx, "nope"); err == nil {
			t.Error("Task(nope) = nil error, want not found")
		}
	})
}
