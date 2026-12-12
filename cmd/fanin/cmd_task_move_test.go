package main

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestTaskMoveCommand(t *testing.T) {
	queue := func(t *testing.T, st *store.Store) {
		t.Helper()
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			for _, id := range []model.TaskID{"a2", "a3"} {
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "task " + string(id), Shape: model.ShapePR}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	rank := func(t *testing.T, st *store.Store, id model.TaskID) int64 {
		t.Helper()
		task, err := st.Task(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		return task.Rank
	}
	t.Run("OA-55_before_moves_the_task_below_the_reference", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		queue(t, st)
		code, out, errOut := ownerRun(t, url, argTask, taskMove, "a3", "--before", "a2")
		if code != cli.ExitOK || !strings.HasPrefix(out, "a3: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if a3, a2 := rank(t, st, "a3"), rank(t, st, "a2"); a3 >= a2 {
			t.Errorf("a3 rank %d, want below a2's %d", a3, a2)
		}
	})
	for _, flag := range []string{flagTop, flagBottom} {
		t.Run("OA-55_"+strings.TrimPrefix(flag, "--")+"_moves_the_task_to_the_end_of_the_queue", func(t *testing.T) {
			st, _, url := startOwnerDaemon(t)
			queue(t, st)
			if code, _, errOut := ownerRun(t, url, argTask, taskMove, "a2", flag); code != cli.ExitOK {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			a2, a3 := rank(t, st, "a2"), rank(t, st, "a3")
			if (flag == flagTop) != (a2 < a3) {
				t.Errorf("a2 rank %d, a3 rank %d after %s", a2, a3, flag)
			}
		})
	}
	t.Run("OA-55_a_running_task_is_refused", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		queue(t, st)
		before := rank(t, st, "a1")
		if code, _, errOut := ownerRun(t, url, argTask, taskMove, "a1", flagTop); code != cli.ExitError ||
			!strings.Contains(errOut, "a1") {
			t.Errorf("exit %d, stderr %q; want 1 naming the task", code, errOut)
		}
		if got := rank(t, st, "a1"); got != before {
			t.Errorf("a1 rank = %d, want the old %d", got, before)
		}
	})
	t.Run("OA-55_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskMove}, {argTask, taskMove, "a2"},
			{argTask, taskMove, "a2", flagTop, flagBottom}, {argTask, taskMove, "a2", "--before", "a3", flagTop},
			{argTask, taskMove, "a2", "--before"}, {argTask, taskMove, "a2", flagTop, "x"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

// The placement flags of task move.
const (
	flagTop    = "--top"
	flagBottom = "--bottom"
)
