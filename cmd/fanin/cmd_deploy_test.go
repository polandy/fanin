package main

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/version"
)

// see SCENARIOS DP-2: a daemon on another commit than the merged head is shown as behind in status and overview.
func TestDeployBehindHead(t *testing.T) {
	dir := t.TempDir()
	if err := deploy.Mark(dir, "deadbeef0001", false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	_, _, url := startDaemonIn(t, dir)
	for _, cmd := range []string{"status", "overview"} {
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, cmd)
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
	if err := deploy.Mark(dir, "abc123def4567890", false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	_, _, url := startDaemonIn(t, dir)
	_, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "status")
	if !strings.Contains(out, "is the merged head") || strings.Contains(out, "BEHIND") {
		t.Errorf("status = %q, want the current line", out)
	}
	_, _, url = startDaemon(t)
	_, out, _ = runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, "status")
	if strings.Contains(out, "deploy:") {
		t.Errorf("status without a record = %q, want no deploy line", out)
	}
}

// see SCENARIOS DP-1: deploy merged and deployed write the record; a bad commit is an error.
// commitAbc1 is the first commit of the deploy record tests.
const commitAbc1 = "abc1"

func TestDeployRecord(t *testing.T) {
	dir := t.TempDir()
	for _, a := range [][]string{{deployCommand, "merged", dir, commitAbc1}, {deployCommand, "deployed", dir, "abc0"}} {
		if code, _, errOut := runArgs(t, defaultRegistry, nil, a...); code != cli.ExitOK {
			t.Fatalf("%v: exit %d, stderr %s", a, code, errOut)
		}
	}
	got, err := deploy.Read(dir)
	if err != nil || got.Merged != commitAbc1 || got.Deployed != "abc0" || len(got.Pending) != 0 {
		t.Fatalf("record = %+v, %v", got, err)
	}
	if code, _, _ := runArgs(t, defaultRegistry, nil, deployCommand, "merged", dir, "main"); code == cli.ExitOK {
		t.Error("a non-hex commit was recorded")
	}
}

// forFlag is the duration flag of deploy drain.
const forFlag = "--for"

// readyLine is what fanin deploy ready prints when a restart is safe.
const readyLine = "ready\n"

// see SCENARIOS DP-3: the deploy waits while a task is in post-merge, and goes when nothing is mid-flight.
func TestDeployReady(t *testing.T) {
	st, _, url := startDaemon(t)
	env := map[string]string{envURL: url, envToken: statusToken}
	if code, out, errOut := runArgs(t, defaultRegistry, env, deployCommand, "ready"); code != cli.ExitOK || out != readyLine {
		t.Fatalf("empty store: exit %d, out %q, stderr %s", code, out, errOut)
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
	code, _, errOut := runArgs(t, defaultRegistry, env, deployCommand, "ready")
	if code == cli.ExitOK || !strings.Contains(errOut, "task m1 is in post-merge") {
		t.Fatalf("post-merge task: exit %d, stderr %q", code, errOut)
	}
}

// see SCENARIOS DP-3: a live project lock blocks the deploy, a stale one does not; every blocker is named.
func TestDeployReadyLocks(t *testing.T) {
	st, _, url := startDaemon(t)
	env := map[string]string{envURL: url, envToken: statusToken}
	ctx := context.Background()
	// r0 names no open task or live run: its lock is stale.
	if err := st.AcquireLock(ctx, store.LockRequest{Project: projGamma, Holder: "r0", Lease: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runArgs(t, defaultRegistry, env, deployCommand, "ready"); code != cli.ExitOK || out != readyLine {
		t.Fatalf("stale lock: exit %d, out %q, stderr %s", code, out, errOut)
	}
	st, _, url = startDaemon(t)
	fillStatus(t, st) // alpha's lock is held by r1, which is still starting; gamma's is stale
	code, _, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, deployCommand, "ready")
	for _, want := range []string{"project alpha is locked by r1", "run r1 of task a1 is starting"} {
		if code == cli.ExitOK || !strings.Contains(errOut, want) {
			t.Errorf("live lock: exit %d, stderr %q, want %q", code, errOut, want)
		}
	}
	if strings.Contains(errOut, "gamma") {
		t.Errorf("stderr %q names the stale lock", errOut)
	}
}

// see SCENARIOS DP-5: a run whose spawn is in flight blocks the deploy; a working run is restart-safe (RP-1).
func TestDeployReadyStartingRun(t *testing.T) {
	st, _, url := startDaemon(t)
	env := map[string]string{envURL: url, envToken: statusToken}
	ctx := context.Background()
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "a1", Number: 1, State: model.RunStarting})
	}); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runArgs(t, defaultRegistry, env, deployCommand, "ready")
	if code == cli.ExitOK || !strings.Contains(errOut, "run r1 of task a1 is starting") {
		t.Fatalf("starting run: exit %d, stderr %q", code, errOut)
	}
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, "r1", model.RunWorking, "")
	}); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runArgs(t, defaultRegistry, env, deployCommand, "ready"); code != cli.ExitOK || out != readyLine {
		t.Fatalf("working run: exit %d, out %q, stderr %s", code, out, errOut)
	}
}

// see SCENARIOS DP-3: deploy idle is the former name of the same check.
func TestDeployIdleAlias(t *testing.T) {
	st, _, url := startDaemon(t)
	env := map[string]string{envURL: url, envToken: statusToken}
	if code, out, errOut := runArgs(t, defaultRegistry, env, deployCommand, "idle"); code != cli.ExitOK || out != readyLine {
		t.Fatalf("empty store: exit %d, out %q, stderr %s", code, out, errOut)
	}
	fillStatus(t, st)
	if code, _, errOut := runArgs(t, defaultRegistry, env, deployCommand, "idle"); code == cli.ExitOK ||
		!strings.Contains(errOut, "project alpha is locked by r1") {
		t.Fatalf("live lock: exit %d, stderr %q", code, errOut)
	}
}

// see SCENARIOS DP-3: an unreachable daemon is an error, never ready.
func TestDeployReadyUnreachable(t *testing.T) {
	srv := httptest.NewServer(nil)
	url := srv.URL
	srv.Close()
	code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, deployCommand, "ready")
	if code == cli.ExitOK || out != "" || !strings.Contains(errOut, "read the snapshot") {
		t.Fatalf("unreachable: exit %d, out %q, stderr %q", code, out, errOut)
	}
}

// see SCENARIOS DP-16: deploy ready names the live run of a pending merged task, even when the task is done, and is
// ready once the run ended, for a task that is not pending, and after a deploy cleared the list; a corrupt record
// is an error, never ready.
func TestDP16DeployReadyPendingTask(t *testing.T) {
	dir := t.TempDir()
	st, _, url := startDaemonIn(t, dir)
	env := map[string]string{envURL: url, envToken: statusToken}
	ctx := context.Background()
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, id := range []model.TaskID{"m1", "m2"} {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Shape: model.ShapePR}); err != nil {
				return err
			}
			for _, state := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge, model.TaskDone} {
				if err := tx.SetTaskState(ctx, id, state, ""); err != nil {
					return err
				}
			}
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "m1", Number: 1, State: model.RunWorking}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "m2", Number: 1, State: model.RunWorking})
	}); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runArgs(t, defaultRegistry, env, deployCommand, "ready"); code != cli.ExitOK || out != readyLine {
		t.Fatalf("task not pending: exit %d, out %q, stderr %s", code, out, errOut)
	}
	if code, _, errOut := runArgs(t, defaultRegistry, nil, deployCommand, "merged", dir, commitAbc1, "m1"); code != cli.ExitOK {
		t.Fatalf("deploy merged: exit %d, stderr %s", code, errOut)
	}
	code, _, errOut := runArgs(t, defaultRegistry, env, deployCommand, "ready")
	want := "run r1 of merged task m1 is still live; its fix is not deployed"
	if code == cli.ExitOK || !strings.Contains(errOut, want) || strings.Contains(errOut, "r2") {
		t.Fatalf("pending m1: exit %d, stderr %q, want only %q", code, errOut, want)
	}
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, "r1", model.RunFailed, "")
	}); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runArgs(t, defaultRegistry, env, deployCommand, "ready"); code != cli.ExitOK || out != readyLine {
		t.Fatalf("run ended: exit %d, out %q, stderr %s", code, out, errOut)
	}
	if err := os.WriteFile(deploy.Path(dir), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runArgs(t, defaultRegistry, env, deployCommand, "ready"); code == cli.ExitOK || out == readyLine {
		t.Fatalf("corrupt record: exit %d, out %q, want an error", code, out)
	}
}

// see SCENARIOS DP-19: deploy drain --for starts the drain, names what is in flight and the deadline.
func TestDeployDrainCommand(t *testing.T) {
	t.Run("DP-19_drain_for_stores_the_drain_and_prints_deadline_and_in_flight", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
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
		code, out, errOut := ownerRun(t, url, deployCommand, deployDrain, forFlag, "2h")
		until := statusT0.Add(2 * time.Hour).Format(time.RFC3339)
		for _, want := range []string{"deploy drain until " + until, "task m1 is in post-merge"} {
			if code != cli.ExitOK || !strings.Contains(out, want) {
				t.Errorf("deploy drain --for 2h: exit %d, out %q, stderr %q, want %q", code, out, errOut, want)
			}
		}
		if d, on, err := st.DeployDrain(ctx); err != nil || !on || !d.Until.Equal(statusT0.Add(2*time.Hour)) {
			t.Errorf("stored drain = %+v %v %v", d, on, err)
		}
	})
	t.Run("DP-19_an_idle_daemon_says_nothing_is_in_flight", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, "r1", model.RunWorking, "started")
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, deployCommand, deployDrain, forFlag, "90m")
		if code != cli.ExitOK || !strings.Contains(out, "nothing in flight") {
			t.Errorf("exit %d, out %q, stderr %q, want nothing in flight", code, out, errOut)
		}
	})
	t.Run("DP-19_usage_errors", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		for _, args := range [][]string{{deployCommand, deployDrain}, {deployCommand, deployDrain, forFlag, "0s"}, {deployCommand, deployDrain, forFlag, "-1h"},
			{deployCommand, deployDrain, forFlag, "soon"}, {deployCommand, deployDrain, forFlag, "1h", argExtra}} {
			if code, _, _ := ownerRun(t, url, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want usage", args, code)
			}
		}
	})
	// see SCENARIOS DP-18: the drain is no restart predicate; ready looks at merge, post-merge and spawn only.
	t.Run("DP-18_ready_ignores_the_drain_and_stays_the_restart_predicate", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		ctx := context.Background()
		if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, "r1", model.RunWorking, "started")
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := ownerRun(t, url, deployCommand, deployDrain, forFlag, "2h"); code != cli.ExitOK {
			t.Fatalf("deploy drain: exit %d %s", code, errOut)
		}
		if code, out, errOut := ownerRun(t, url, deployCommand, "ready"); code != cli.ExitOK || out != readyLine {
			t.Fatalf("ready in a drain with nothing in flight: exit %d, out %q, stderr %q", code, out, errOut)
		}
		if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "w1", Project: projAlpha, Shape: model.ShapePR}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "w1", model.TaskRunning, "dispatched"); err != nil {
				return err
			}
			return tx.CreateRun(ctx, model.Run{ID: "w1-1", TaskID: "w1", Number: 1, State: model.RunWorking})
		}); err != nil {
			t.Fatal(err)
		}
		if code, out, errOut := ownerRun(t, url, deployCommand, "ready"); code != cli.ExitOK || out != readyLine {
			t.Errorf("ready with a working run in a drain: exit %d, out %q, stderr %q, want ready", code, out, errOut)
		}
		if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "w1", model.TaskGating, "pr"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "w1", model.TaskPostMerge, "merged #2")
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := ownerRun(t, url, deployCommand, "ready"); code == cli.ExitOK || !strings.Contains(errOut, "task w1 is in post-merge") {
			t.Errorf("ready with a post-merge task in a drain: exit %d, stderr %q, want not ready", code, errOut)
		}
	})
}

// see SCENARIOS DP-16: deploy deployed with a repository clears only the pending tasks whose merge is an ancestor of
// the deployed commit; a git failure is an error and leaves the record.
func TestDeployDeployedCoverage(t *testing.T) {
	const repo = "/r/self"
	ancestor := func(merge string) []string {
		return []string{gitProgram, "-C", repo, "merge-base", "--is-ancestor", merge, "abc2"}
	}
	dir := t.TempDir()
	for _, m := range [][]string{{commitAbc1, "t1"}, {"abc3", "t3"}} {
		if err := deploy.MarkMerged(dir, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	r := testutil.NewRecordingRunner(t)
	r.Expect(ancestor(commitAbc1), testutil.Reply{})
	r.Expect(ancestor("abc3"), testutil.Reply{ExitCode: 1})
	prev := deployRunner
	deployRunner = r
	t.Cleanup(func() { deployRunner = prev })
	if code, _, errOut := runArgs(t, defaultRegistry, nil, deployCommand, "deployed", dir, "abc2", repo); code != cli.ExitOK {
		t.Fatalf("deployed: exit %d, stderr %s", code, errOut)
	}
	got, err := deploy.Read(dir)
	if err != nil || got.Deployed != "abc2" || len(got.Pending) != 1 || got.Pending[0].Task != "t3" {
		t.Fatalf("record = %+v, %v", got, err)
	}
	r2 := testutil.NewRecordingRunner(t)
	r2.Expect(ancestor("abc3"), testutil.Reply{ExitCode: 128})
	deployRunner = r2
	if code, _, _ := runArgs(t, defaultRegistry, nil, deployCommand, "deployed", dir, "abc2", repo); code == cli.ExitOK {
		t.Error("a failing git check recorded the deploy")
	}
}

// see SCENARIOS DP-33: status and overview print the wait min_interval holds next to the deploy line.
func TestDP33DeployIntervalWaitLine(t *testing.T) {
	dir := t.TempDir()
	if err := deploy.Mark(dir, "deadbeef0001", false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	st, _, url := startDaemonIn(t, dir)
	detail := "the last deploy was at 10:00; next not before 12:00"
	err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDeployWaiting, Project: projAlpha, Detail: detail,
			Attrs: model.Attrs{model.AttrReason: string(model.WaitInterval)}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"status", "overview"} {
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, cmd)
		if code != cli.ExitOK {
			t.Fatalf("%s: exit %d, stderr %s", cmd, code, errOut)
		}
		want := "deploy: waiting (interval): " + detail + "\n"
		if !strings.Contains(out, want) {
			t.Errorf("%s = %q, want it to contain %q", cmd, out, want)
		}
	}
}
