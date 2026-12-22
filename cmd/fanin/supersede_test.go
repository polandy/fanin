package main

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// redoTitle names the replacement task.
const redoTitle = "redo"

// cancelA1 cancels a1 and queues the redo a3.
func cancelA1(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "a3", Project: projAlpha, Title: redoTitle, Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "obsolete")
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTaskSupersedeCommand(t *testing.T) {
	t.Run("OA-48_supersede_points_the_old_task_at_the_new_one", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		cancelA1(t, st)
		code, out, errOut := ownerRun(t, url, argTask, taskSupersede, "a1", "a3", flagReason, redoTitle)
		if code != cli.ExitOK || !strings.HasPrefix(out, "a1: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if task, err := st.Task(context.Background(), "a1"); err != nil || task.SupersededBy != "a3" {
			t.Errorf("a1 = %+v %v, want superseded by a3", task, err)
		}
	})
	t.Run("OA-48_supersede_of_itself_fails_naming_the_rule", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		cancelA1(t, st)
		code, _, errOut := ownerRun(t, url, argTask, taskSupersede, "a1", "a1")
		if code != cli.ExitError || !strings.Contains(errOut, "itself") {
			t.Errorf("exit %d, stderr %q; want 1 naming the rule", code, errOut)
		}
	})
	t.Run("OA-48_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskSupersede}, {argTask, taskSupersede, "a1"},
			{argTask, taskSupersede, "a1", "a2", "a3"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
	t.Run("OA-49_cancel_with_a_replacement_sets_superseded_by", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a3", Project: projAlpha, Title: redoTitle, Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := ownerRun(t, url, argTask, taskCancel, "a1", "--replacement", "a3"); code != cli.ExitOK {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		approveAll(t, url)
		if task, err := st.Task(context.Background(), "a1"); err != nil || task.SupersededBy != "a3" {
			t.Errorf("a1 = %+v %v, want superseded by a3", task, err)
		}
	})
}

func TestTaskAddReplaces(t *testing.T) {
	t.Run("OA-49_add_with_replaces_supersedes_the_old_task", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "old", Project: projAlpha, Title: "old", Shape: model.ShapePR}); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "old", model.TaskCanceled, "obsolete")
		}); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, redoTitle, "--replaces", "old")
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 {
			t.Fatalf("exit %d, stderr %q, tasks %+v; want one queued", code, errOut, ts)
		}
		if old, err := st.Task(context.Background(), "old"); err != nil || old.SupersededBy != ts[0].ID {
			t.Errorf("old = %+v %v, want superseded by %s", old, err, ts[0].ID)
		}
	})
	t.Run("OA-49_add_replacing_a_live_task_queues_nothing", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "live", Project: projAlpha, Title: "live", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, redoTitle, "--replaces", "live")
		if code == cli.ExitOK || len(queued(t, st)) != 1 || !strings.Contains(errOut, "failed or canceled") {
			t.Errorf("exit %d, stderr %q; want an error naming the rule and nothing queued", code, errOut)
		}
	})
}
