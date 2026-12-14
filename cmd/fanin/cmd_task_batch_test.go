package main

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestTaskBatchCommand(t *testing.T) {
	queue := func(t *testing.T, st *store.Store) {
		t.Helper()
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			for _, id := range []model.TaskID{"a2", "a3", "a4"} {
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "task " + string(id), Shape: model.ShapePR}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	task := func(t *testing.T, st *store.Store, id model.TaskID) model.Task {
		t.Helper()
		got, err := st.Task(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	t.Run("OA-61_a_batch_applies_and_prints_the_undo_command", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		queue(t, st)
		code, out, errOut := ownerRun(t, url, argTask, taskBatch, projAlpha, "a4=top", "a3=after:a4", "a2=high")
		if code != cli.ExitOK {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if a4, a2 := task(t, st, "a4"), task(t, st, "a2"); a4.Rank >= a2.Rank || a2.Priority != model.PriorityHigh {
			t.Errorf("a4 rank %d, a2 rank %d priority %s", a4.Rank, a2.Rank, a2.Priority)
		}
		i := strings.Index(out, "fanin task batch ")
		if i < 0 {
			t.Fatalf("stdout %q names no undo command", out)
		}
		undo := strings.Fields(strings.TrimSpace(out[i:]))[1:]
		if code, out, errOut := ownerRun(t, url, undo...); code != cli.ExitOK {
			t.Fatalf("undo %v: exit %d, stdout %q, stderr %q", undo, code, out, errOut)
		}
		if a2 := task(t, st, "a2"); a2.Priority != model.PriorityNormal {
			t.Errorf("a2 priority after undo %s, want normal", a2.Priority)
		}
		if code, _, errOut := ownerRun(t, url, undo...); code != cli.ExitError || !strings.Contains(errOut, "changed") {
			t.Errorf("a second undo: exit %d, stderr %q; want 1 saying the queue changed", code, errOut)
		}
	})

	t.Run("OA-61_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskBatch}, {argTask, taskBatch, projAlpha},
			{argTask, taskBatch, projAlpha, "a2"}, {argTask, taskBatch, projAlpha, "a2=sideways"},
			{argTask, taskBatch, projAlpha, "a2=before"}, {argTask, taskBatch, projAlpha, "--revision", "x", "a2=top"},
			{argTask, taskBatch, "--revision", "3"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}
