package main

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/version"
)

// see SCENARIOS DP-2: a daemon on another commit than the merged head is shown as behind in status and overview.
func TestDeployBehindHead(t *testing.T) {
	dir := t.TempDir()
	if err := deploy.Mark(dir, "deadbeef0001", false); err != nil {
		t.Fatal(err)
	}
	_, _, url := startDaemonIn(t, dir)
	for _, cmd := range []string{"status", "overview"} {
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url}, cmd)
		if code != cli.ExitOK {
			t.Fatalf("%s: exit %d, stderr %s", cmd, code, errOut)
		}
		want := "deploy: BEHIND head: running " + version.CommitID() + ", merged deadbeef0001\n"
		if !strings.Contains(out, want) {
			t.Errorf("%s = %q, want it to contain %q", cmd, out, want)
		}
	}
}

// see SCENARIOS DP-2: a daemon on the merged head is not behind; without a record nothing is shown.
func TestDeployCurrentAndAbsent(t *testing.T) {
	old := version.Commit
	t.Cleanup(func() { version.Commit = old })
	version.Commit = "abc123def456"
	dir := t.TempDir()
	if err := deploy.Mark(dir, "abc123def4567890", false); err != nil {
		t.Fatal(err)
	}
	_, _, url := startDaemonIn(t, dir)
	_, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "status")
	if !strings.Contains(out, "is the merged head") || strings.Contains(out, "BEHIND") {
		t.Errorf("status = %q, want the current line", out)
	}
	_, _, url = startDaemon(t)
	_, out, _ = runArgs(t, defaultRegistry, map[string]string{envURL: url}, "status")
	if strings.Contains(out, "deploy:") {
		t.Errorf("status without a record = %q, want no deploy line", out)
	}
}

// see SCENARIOS DP-1: deploy merged and deployed write the record; a bad commit is an error.
func TestDeployRecord(t *testing.T) {
	dir := t.TempDir()
	for _, a := range [][]string{{"deploy", "merged", dir, "abc1"}, {"deploy", "deployed", dir, "abc0"}} {
		if code, _, errOut := runArgs(t, defaultRegistry, nil, a...); code != cli.ExitOK {
			t.Fatalf("%v: exit %d, stderr %s", a, code, errOut)
		}
	}
	got, err := deploy.Read(dir)
	if err != nil || got != (deploy.State{Merged: "abc1", Deployed: "abc0"}) {
		t.Fatalf("record = %+v, %v", got, err)
	}
	if code, _, _ := runArgs(t, defaultRegistry, nil, "deploy", "merged", dir, "main"); code == cli.ExitOK {
		t.Error("a non-hex commit was recorded")
	}
}

// see SCENARIOS DP-3: the deploy waits while a task is in post-merge or a live lock exists, and goes when idle.
func TestDeployIdle(t *testing.T) {
	st, _, url := startDaemon(t)
	env := map[string]string{envURL: url}
	if code, out, errOut := runArgs(t, defaultRegistry, env, "deploy", "idle"); code != cli.ExitOK || out != "idle\n" {
		t.Fatalf("idle store: exit %d, out %q, stderr %s", code, out, errOut)
	}
	ctx := context.Background()
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "m1", Project: projAlpha, Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, state := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge} {
			if err := tx.SetTaskState(ctx, "m1", state, "merged #1"); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runArgs(t, defaultRegistry, env, "deploy", "idle")
	if code == cli.ExitOK || !strings.Contains(errOut, "m1 is in post-merge") {
		t.Fatalf("post-merge task: exit %d, stderr %q", code, errOut)
	}
}
