package main

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS WD-30
func TestTaskRepair(t *testing.T) {
	t.Run("WD-30_task_repair_runs_the_named_repair", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "u1", Project: projAlpha, Title: "stuck", Shape: model.ShapePR,
				State: model.TaskRunning}); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: projAlpha, TaskID: "u1",
				Detail: "no driver", Attrs: model.Attrs{model.AttrRepair: string(model.RepairResume),
					model.AttrTaskState: string(model.TaskRunning)}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, "task", "repair", "u1")
		got, err := st.Task(context.Background(), "u1")
		if err != nil {
			t.Fatal(err)
		}
		if code != cli.ExitOK || got.State != model.TaskQueued || !strings.Contains(out, string(model.RepairResume)) {
			t.Errorf("exit %d, stdout %q, stderr %q, state %s; want queued by resume", code, out, errOut, got.State)
		}
		code, _, errOut = ownerRun(t, url, "task", "repair", "u1")
		if code == cli.ExitOK || !strings.Contains(errOut, "driver again") {
			t.Errorf("second repair exit %d, stderr %q; want refused with the reason", code, errOut)
		}
	})
	t.Run("WD-30_task_repair_needs_one_task", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if code, _, _ := ownerRun(t, url, "task", "repair"); code != cli.ExitUsage {
			t.Errorf("exit %d, want usage", code)
		}
	})
}
