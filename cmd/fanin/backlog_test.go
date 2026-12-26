package main

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func addBacklog(t *testing.T, st *store.Store, id model.TaskID) {
	t.Helper()
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "idea " + string(id),
			Shape: model.ShapePR, State: model.TaskBacklog})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBacklogCommands(t *testing.T) {
	t.Run("CH-13_task_add_backlog_files_the_task_in_the_backlog", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "idea", "--backlog")
		ts := queued(t, st)
		if code != cli.ExitOK || len(ts) != 1 || ts[0].State != model.TaskBacklog {
			t.Errorf("exit %d, stderr %q, tasks %+v; want one backlog task", code, errOut, ts)
		}
	})
	t.Run("CH-13_backlog_with_a_pr_or_after_is_a_usage_error", func(t *testing.T) {
		st, url := startIntakeDaemon(t)
		code, _, errOut := taskRun(t, url, "task", "add", flagAccept, "--project", projAlpha, flagTask, "idea", "--backlog",
			"--branch", "feat/x", "--pr", "7")
		if code != cli.ExitUsage || len(queued(t, st)) != 0 || !strings.Contains(errOut, string(model.TaskBacklog)) {
			t.Errorf("exit %d, stderr %q; want usage error naming backlog, nothing queued", code, errOut)
		}
	})
	t.Run("CH-14_task_promote_queues_the_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		addBacklog(t, st, "b1")
		code, out, errOut := ownerRun(t, url, "task", "promote", "b1")
		got, err := st.Task(context.Background(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		if code != cli.ExitOK || got.State != model.TaskQueued {
			t.Errorf("exit %d, stdout %q, stderr %q, state %s; want queued", code, out, errOut, got.State)
		}
	})
	t.Run("CH-15_task_drop_cancels_a_backlog_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		addBacklog(t, st, "b1")
		code, out, errOut := ownerRun(t, url, "task", "drop", "b1")
		got, err := st.Task(context.Background(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		if code != cli.ExitOK || got.State != model.TaskCanceled {
			t.Errorf("exit %d, stdout %q, stderr %q, state %s; want canceled", code, out, errOut, got.State)
		}
	})
	t.Run("CH-16_status_counts_and_overview_lists_the_backlog_apart", func(t *testing.T) {
		st, _, url := startDaemon(t)
		addBacklog(t, st, "b1")
		addBacklog(t, st, "b2")
		code, lines, errOut := statusRun(t, url, projAlpha)
		if want := "open: backlog 2"; code != cli.ExitOK || len(lines) != 1 || !strings.HasSuffix(lines[0], want) {
			t.Errorf("exit %d, status %q, stderr %q, want it to end in %q: backlog is no ready work", code, lines, errOut, want)
		}
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "overview", projAlpha)
		if code != cli.ExitOK || !strings.Contains(out, "backlog (2):") || !strings.Contains(out, "b1 idea b1") {
			t.Errorf("exit %d, overview %q, stderr %q; want a backlog section with both ideas", code, out, errOut)
		}
		if !strings.Contains(out, "next (0):") {
			t.Errorf("overview %q: backlog tasks must not be listed under next", out)
		}
	})
}
