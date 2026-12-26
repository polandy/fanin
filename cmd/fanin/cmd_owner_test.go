package main

import (
	"context"
	"errors"
	"flag"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

var errPaneGone = errors.New("pane gone")

type cliDeliverer struct {
	got []owner.Delivery
	err error
}

// argWhy is a flag no owner command knows.
const argWhy = "--why"

func (d *cliDeliverer) Deliver(_ context.Context, del owner.Delivery) error {
	if d.err != nil {
		return d.err
	}
	d.got = append(d.got, del)
	return nil
}

// startOwnerDaemon serves the API with the owner channel; task a1 of alpha runs in r1 and asks a dialog question.
func startOwnerDaemon(t *testing.T) (*store.Store, *cliDeliverer, string) {
	t.Helper()
	return startOwnerDaemonWith(t, []string{"yes", "no"})
}

// startOwnerDaemonWith is startOwnerDaemon with the dialog's options given.
func startOwnerDaemonWith(t *testing.T, options []string) (*store.Store, *cliDeliverer, string) {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewManual(statusT0)
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	del := &cliDeliverer{}
	svc := owner.New(st, del, nil)
	svc.SetLaneCheck(testLanes)
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	h, err := api.New(api.Config{Source: st, OwnerToken: statusToken, ConfirmToken: statusConfirm, Clock: clk, Registry: reg,
		Projects: fixed([]string{projAlpha}), Owner: svc, Decisions: svc, Lessons: st})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	err = st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "a1", Number: 1})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AskDialog(ctx, owner.Dialog{TaskID: "a1", RunID: "r1", Text: "Proceed?",
		Options: options}); err != nil {
		t.Fatal(err)
	}
	return st, del, srv.URL
}

// statusConfirm is the confirm token of the owner daemon.
const statusConfirm = "confirm-secret"

// approveAll approves every pending confirmation of the daemon at url with the confirm token.
func approveAll(t *testing.T, url string) {
	t.Helper()
	ctx := context.Background()
	list, err := client.New(url, statusToken, nil).Confirmations(ctx)
	if err != nil || len(list.Confirmations) == 0 {
		t.Fatalf("Confirmations = %+v %v, want the pending go or cancel", list, err)
	}
	for _, c := range list.Confirmations {
		if _, err := client.New(url, statusConfirm, nil).Approve(ctx, c.ID); err != nil {
			t.Fatalf("Approve %s: %v", c.ID, err)
		}
	}
}

func ownerRun(t *testing.T, url string, args ...string) (int, string, string) {
	t.Helper()
	return runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: statusToken}, args...)
}

const fixCITitle = "fix CI"

func TestAnswerCommand(t *testing.T) {
	t.Run("OA-101_an_empty_note_is_a_usage_error", func(t *testing.T) {
		_, del, url := startOwnerDaemon(t)
		if code, _, _ := ownerRun(t, url, "answer", "a1", "1", "--note", " "); code != cli.ExitUsage || len(del.got) != 0 {
			t.Errorf("exit %d, sent %v, want %d and nothing sent", code, del.got, cli.ExitUsage)
		}
	})
	t.Run("OA-1_option_number_is_delivered", func(t *testing.T) {
		_, del, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, "answer", "a1", "2")
		if code != cli.ExitOK || out != "a1: option 2: no\n" || len(del.got) != 1 {
			t.Errorf("exit %d, stdout %q, stderr %q, sent %v", code, out, errOut, del.got)
		}
	})
	t.Run("OA-1_free_text_is_refused_with_the_options", func(t *testing.T) {
		_, del, url := startOwnerDaemon(t)
		code, _, errOut := ownerRun(t, url, "answer", "a1", "go", "ahead")
		if code != cli.ExitError || !strings.Contains(errOut, "1) yes, 2) no") || len(del.got) != 0 {
			t.Errorf("exit %d, stderr %q, sent %v; want a refusal listing the options", code, errOut, del.got)
		}
	})
	t.Run("OA-21_text_without_a_free_text_option_is_refused", func(t *testing.T) {
		_, del, url := startOwnerDaemon(t)
		code, _, errOut := ownerRun(t, url, "answer", "a1", "--text", "a table")
		if code != cli.ExitError || !strings.Contains(errOut, "no free-text option") || len(del.got) != 0 {
			t.Errorf("exit %d, stderr %q, sent %v; want a refusal and nothing sent", code, errOut, del.got)
		}
	})
	t.Run("OA-21_flags_after_the_positional_answer_are_flags", func(t *testing.T) {
		_, del, url := startOwnerDaemonWith(t, []string{"yes", "Type something."})
		code, _, errOut := ownerRun(t, url, "answer", "a1", "2", "--text", "a table")
		if code != cli.ExitOK || len(del.got) != 1 || del.got[0].Option != 2 || del.got[0].Typed != "a table" {
			t.Errorf("exit %d, stderr %q, sent %+v; want option 2 with the note", code, errOut, del.got)
		}
	})
	t.Run("OA-21_trailing_text_on_a_plain_option_is_refused_not_misread", func(t *testing.T) {
		_, del, url := startOwnerDaemon(t)
		code, _, errOut := ownerRun(t, url, "answer", "a1", "1", "--text", "x")
		if code != cli.ExitError || !strings.Contains(errOut, "not a free-text option") || len(del.got) != 0 {
			t.Errorf("exit %d, stderr %q, sent %v; want the option+text refusal and nothing sent", code, errOut, del.got)
		}
	})
	t.Run("OA-1_dashes_inside_a_quoted_answer_stay_free_text", func(t *testing.T) {
		_, del, url := startOwnerDaemon(t)
		code, _, errOut := ownerRun(t, url, "answer", "a1", "go --text ahead")
		if code != cli.ExitError || !strings.Contains(errOut, "no option number") || len(del.got) != 0 {
			t.Errorf("exit %d, stderr %q, sent %v; want the whole string treated as one free-text answer", code, errOut, del.got)
		}
	})
	t.Run("OA-3_failed_delivery_exits_one", func(t *testing.T) {
		_, del, url := startOwnerDaemon(t)
		del.err = errPaneGone
		if code, _, errOut := ownerRun(t, url, "answer", "a1", "1"); code != cli.ExitError {
			t.Errorf("exit %d, stderr %q; want 1", code, errOut)
		}
	})
	t.Run("OA-9_answer_to_a_question_answered_in_the_pane_is_stale", func(t *testing.T) {
		st, del, url := startOwnerDaemon(t)
		ctx := context.Background()
		q, err := st.OpenTaskQuestion(ctx, "a1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := owner.New(st, del, nil).AnsweredInPane(ctx, "r1"); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := ownerRun(t, url, "answer", "a1", "--question", q.ID, "--revision",
			strconv.FormatInt(q.TaskRevision, 10), "1")
		if code != cli.ExitError || !strings.Contains(errOut, owner.AnsweredInPaneAnswer) || len(del.got) != 0 {
			t.Errorf("exit %d, stderr %q, sent %v; want a stale refusal and nothing sent", code, errOut, del.got)
		}
	})
	t.Run("OA-9_bound_answer_is_delivered", func(t *testing.T) {
		st, del, url := startOwnerDaemon(t)
		q, err := st.OpenTaskQuestion(context.Background(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, "answer", "a1", "--question", q.ID, "--revision",
			strconv.FormatInt(q.TaskRevision, 10), "2")
		if code != cli.ExitOK || out != "a1: option 2: no\n" || len(del.got) != 1 {
			t.Errorf("exit %d, stdout %q, stderr %q, sent %v", code, out, errOut, del.got)
		}
	})
	t.Run("bad_revision_is_a_usage_error", func(t *testing.T) {
		if code, _, _ := ownerRun(t, "", "answer", "a1", "--revision", "x", "1"); code != cli.ExitUsage {
			t.Errorf("exit %d, want %d", code, cli.ExitUsage)
		}
	})
	t.Run("missing_answer_is_a_usage_error", func(t *testing.T) {
		if code, _, _ := ownerRun(t, "", "answer", "a1"); code != cli.ExitUsage {
			t.Errorf("exit %d, want %d", code, cli.ExitUsage)
		}
	})
}

func TestGoHoldPauseCommands(t *testing.T) {
	t.Run("OA-6_go_on_a_ready_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, "answer", "a1", "1"); code != cli.ExitOK {
			t.Fatalf("answer: exit %d %s", code, errOut)
		}
		err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskGating, ""); err != nil {
				return err
			}
			return readyAt(ctx, tx, "a1")
		})
		if err != nil {
			t.Fatal(err)
		}
		if code, out, errOut := ownerRun(t, url, "go", "a1"); code != cli.ExitOK || !strings.HasPrefix(out, "a1: ") {
			t.Errorf("go: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if task, err := st.Task(context.Background(), "a1"); err != nil || task.State != model.TaskGating {
			t.Errorf("task before the approval = %v %v, want gating", task.State, err)
		}
		approveAll(t, url)
	})
	t.Run("go_on_a_task_that_is_not_ready_fails", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if code, _, _ := ownerRun(t, url, "go", "a1"); code != cli.ExitError {
			t.Errorf("exit %d, want %d", code, cli.ExitError)
		}
	})
	t.Run("MG-4_hold_lift", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{ID: "h1", Project: projAlpha, Kind: model.HoldMerge, Reason: "hook broke"})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := ownerRun(t, url, holdCmd, "lift", "h1"); code != cli.ExitOK {
			t.Fatalf("hold lift: exit %d %s", code, errOut)
		}
		if holds, err := st.AllHolds(context.Background()); err != nil || len(holds) != 0 {
			t.Errorf("holds = %v %v, want none", holds, err)
		}
	})
	t.Run("MG-8_hold_add_ci_opens_a_ci_hold_for_a_queued_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: fixOne, Project: projAlpha, Title: fixCITitle, Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, holdCmd, holdAdd, "ci", "--project", projAlpha, "--fix", fixOne,
			flagReason, "job timeout")
		if code != cli.ExitOK || !strings.HasPrefix(out, projAlpha+": ci hold ") {
			t.Fatalf("hold add ci: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		holds, err := st.AllHolds(context.Background())
		if err != nil || len(holds) != 1 || holds[0].Kind != model.HoldCI || holds[0].FixTask != fixOne {
			t.Errorf("holds = %+v %v, want one ci hold for fix1", holds, err)
		}
		if code, _, _ := ownerRun(t, url, holdCmd, holdAdd, "ci", "--project", projAlpha, "--fix", "nope"); code == cli.ExitOK {
			t.Error("hold add ci with an unknown task succeeded, want a failure")
		}
	})
	t.Run("FX-2_hold_add_ci_scope_branches_opens_a_branches_hold_and_an_unknown_scope_fails", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: fixOne, Project: projAlpha, Title: fixCITitle, Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, _ := ownerRun(t, url, holdCmd, holdAdd, "ci", "--project", projAlpha, "--fix", fixOne,
			"--scope", "everything"); code == cli.ExitOK {
			t.Error("hold add ci --scope everything succeeded, want a failure")
		}
		if code, _, _ := ownerRun(t, url, holdCmd, holdAdd, "ci", "--project", projAlpha, "--fix", fixOne,
			"--scope", "branches", "--prs", "12,x"); code == cli.ExitOK {
			t.Error("hold add ci --prs 12,x succeeded, want a failure")
		}
		code, out, errOut := ownerRun(t, url, holdCmd, holdAdd, "ci", "--project", projAlpha, "--fix", fixOne,
			"--scope", "branches", "--prs", "12,15")
		if code != cli.ExitOK {
			t.Fatalf("hold add ci --scope branches: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		holds, err := st.AllHolds(context.Background())
		if err != nil || len(holds) != 1 || holds[0].Scope != model.HoldScopeBranches ||
			!slices.Equal(holds[0].PRs, []int{12, 15}) {
			t.Errorf("holds = %+v %v, want one branches hold on PRs 12 and 15", holds, err)
		}
	})
	t.Run("MG-31_hold_add_release_opens_a_release_hold_on_the_PR", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, holdCmd, holdAdd, holdRelease, projectFlag, projAlpha, flagPR, "7",
			flagReason, "release v1.2.0")
		if code != cli.ExitOK || !strings.HasPrefix(out, projAlpha+": release hold ") {
			t.Fatalf("hold add release: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		holds, err := st.AllHolds(context.Background())
		if err != nil || len(holds) != 1 || holds[0].Kind != model.HoldRelease || holds[0].PR != 7 {
			t.Errorf("holds = %+v %v, want one release hold on PR 7", holds, err)
		}
		if code, _, _ := ownerRun(t, url, holdCmd, holdAdd, holdRelease, projectFlag, projAlpha, flagPR, "7"); code == cli.ExitOK {
			t.Error("a second hold add release on the same PR succeeded, want a failure")
		}
	})
	t.Run("MG-8_hold_fix_points_a_ci_hold_at_an_existing_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			for _, id := range []model.TaskID{fixOne, "fix2"} {
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: fixCITitle, Shape: model.ShapePR}); err != nil {
					return err
				}
			}
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, FixTask: fixOne})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		holds, err := st.AllHolds(context.Background())
		if err != nil || len(holds) != 1 {
			t.Fatalf("holds = %v %v", holds, err)
		}
		if code, out, errOut := ownerRun(t, url, holdCmd, holdFix, holds[0].ID, "fix2"); code != cli.ExitOK ||
			!strings.Contains(out, "fix2") {
			t.Fatalf("hold fix: exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if holds, err := st.AllHolds(context.Background()); err != nil || holds[0].FixTask != "fix2" {
			t.Errorf("holds = %+v %v, want the hold on fix2", holds, err)
		}
		if code, _, _ := ownerRun(t, url, holdCmd, holdFix, holds[0].ID, "nope"); code == cli.ExitOK {
			t.Error("hold fix with an unknown task succeeded, want a failure")
		}
		if code, _, _ := ownerRun(t, url, holdCmd, holdFix, holds[0].ID); code != cli.ExitUsage {
			t.Errorf("hold fix without a task: exit %d, want usage", code)
		}
	})
	// see SCENARIOS FP-2, CH-3
	t.Run("FP-2_CH-3_pause_and_resume", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, "pause", projAlpha); code != cli.ExitOK {
			t.Fatalf("pause: exit %d %s", code, errOut)
		}
		if p, err := st.Paused(context.Background(), projAlpha); err != nil || !p {
			t.Fatalf("paused = %v %v, want true", p, err)
		}
		if code, _, errOut := ownerRun(t, url, "resume", projAlpha); code != cli.ExitOK {
			t.Fatalf("resume: exit %d %s", code, errOut)
		}
		if p, err := st.Paused(context.Background(), projAlpha); err != nil || p {
			t.Errorf("paused = %v %v, want false", p, err)
		}
	})
	// see SCENARIOS FP-13, FP-16
	t.Run("FP-13_FP-16_pause_for_and_status_shows_resume_at", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if code, out, errOut := ownerRun(t, url, "pause", projAlpha, "--for", "2h"); code != cli.ExitOK ||
			!strings.Contains(out, "resumes after 2h0m0s") {
			t.Fatalf("pause --for: exit %d %q %s", code, out, errOut)
		}
		pauses, err := st.Pauses(context.Background())
		if err != nil || len(pauses) != 1 || pauses[0].ResumeAt.IsZero() {
			t.Fatalf("pauses = %+v %v, want one with a resume_at", pauses, err)
		}
		code, out, errOut := ownerRun(t, url, "status", projAlpha)
		want := "project paused (since " + pauses[0].RequestedAt.UTC().Format(time.RFC3339) + ", resume_at " +
			pauses[0].ResumeAt.UTC().Format(time.RFC3339) + ")"
		if code != cli.ExitOK || !strings.Contains(out, want) {
			t.Errorf("status: exit %d %q %s, want it to contain %q", code, out, errOut, want)
		}
		for _, bad := range []string{"0s", "-1h", "soon"} {
			if code, _, _ := ownerRun(t, url, "pause", projAlpha, "--for", bad); code != cli.ExitUsage {
				t.Errorf("pause --for %s: exit %d, want usage", bad, code)
			}
		}
	})
	t.Run("usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{"go"}, {holdCmd, "drop", "h1"}, {holdCmd, holdAdd, "merge"}, {holdCmd, holdAdd, "ci", "--project", "alpha"},
			{holdCmd, holdAdd, holdRelease, projectFlag, projAlpha}, {holdCmd, holdAdd, holdRelease, flagPR, "7"},
			{holdCmd, holdAdd, holdRelease, projectFlag, projAlpha, flagPR, "x"}, {"pause"}, {"resume", "a", "b"},
			{"wait", "--after", "x"}, {"wait", argExtra}, {"go", "a1"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

// flagPR names the release PR of hold add release.
const flagPR = "--pr"

func TestTaskCancelCommand(t *testing.T) {
	t.Run("OA-8_cancel_ends_the_task_with_the_reason", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, argTask, taskCancel, "a1", flagReason, "merged outside fanind")
		if code != cli.ExitOK || !strings.HasPrefix(out, "a1: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		approveAll(t, url)
		task, err := st.Task(context.Background(), "a1")
		if err != nil || task.State != model.TaskCanceled {
			t.Errorf("task = %v %v, want %s", task.State, err, model.TaskCanceled)
		}
	})
	t.Run("OA-22_cancel_with_a_replacement_moves_the_waits", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "waits on a1", Shape: model.ShapePR,
				After: []model.TaskID{"a1"}}); err != nil {
				return err
			}
			return tx.CreateTask(ctx, model.Task{ID: "a3", Project: projAlpha, Title: "redo", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, argTask, taskCancel, "a1", "--replacement", "a3")
		if code != cli.ExitOK || !strings.HasPrefix(out, "a1: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		approveAll(t, url)
		task, err := st.Task(context.Background(), "a2")
		if err != nil || len(task.After) != 1 || task.After[0] != "a3" {
			t.Errorf("a2 after = %v %v, want [a3]", task.After, err)
		}
	})
	t.Run("OA-22_cancel_cascade_cancels_the_dependents", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "waits on a1", Shape: model.ShapePR,
				After: []model.TaskID{"a1"}})
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, argTask, taskCancel, "a1", "--cascade")
		if code != cli.ExitOK || !strings.HasPrefix(out, "a1: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		approveAll(t, url)
		task, err := st.Task(context.Background(), "a2")
		if err != nil || task.State != model.TaskCanceled {
			t.Errorf("a2 = %v %v, want %s", task.State, err, model.TaskCanceled)
		}
	})
	t.Run("OA-8_cancel_of_an_unknown_task_fails", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, argTask, taskCancel, "nope"); code != cli.ExitError ||
			!strings.Contains(errOut, "nope") {
			t.Errorf("exit %d, stderr %q; want 1 naming the task", code, errOut)
		}
	})
	t.Run("OA-8_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskCancel}, {argTask, taskCancel, flagReason, "x"},
			{argTask, taskCancel, "a1", "a2"}, {argTask, taskCancel, "a1", argWhy, "x"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

func TestTaskResumeCommand(t *testing.T) {
	t.Run("OA-11_resume_queues_the_needs_owner_task_with_the_reason", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, argTask, taskResume, "a1", flagReason, "budget raised")
		if code != cli.ExitOK || !strings.HasPrefix(out, "a1: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		task, err := st.Task(context.Background(), "a1")
		if err != nil || task.State != model.TaskQueued {
			t.Errorf("task = %v %v, want %s", task.State, err, model.TaskQueued)
		}
	})
	t.Run("OA-100_resume_with_a_note_stores_it_and_an_empty_note_is_refused", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if code, _, _ := ownerRun(t, url, argTask, taskResume, "a1", "--note", " "); code != cli.ExitUsage {
			t.Errorf("empty note: exit %d, want %d", code, cli.ExitUsage)
		}
		code, _, errOut := ownerRun(t, url, argTask, taskResume, "a1", "--note", "the stub is wrong")
		if code != cli.ExitOK {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		evs, err := st.TaskEventsOfType(context.Background(), "a1", model.EventOwnerNote)
		if err != nil || len(evs) != 1 || evs[0].Detail != "the stub is wrong" {
			t.Errorf("owner_note events = %+v %v, want one with the note", evs, err)
		}
	})
	t.Run("OA-104_the_note_help_names_the_rule", func(t *testing.T) {
		var req wire.AnswerRequest
		resume, _, _ := resumeFlags()
		answer, _ := answerFlags(&req)
		for _, fs := range []*flag.FlagSet{resume, answer} {
			f := fs.Lookup("note")
			if f == nil || !strings.Contains(f.Usage, "a run that reported blocked is told to take its own recommendation") {
				t.Errorf("%s: --note help = %v, want the rule for a resume without a note", fs.Name(), f)
			}
		}
	})
	t.Run("OA-11_resume_of_an_unknown_task_fails", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, argTask, taskResume, "nope"); code != cli.ExitError ||
			!strings.Contains(errOut, "nope") {
			t.Errorf("exit %d, stderr %q; want 1 naming the task", code, errOut)
		}
	})
	t.Run("OA-11_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskResume}, {argTask, taskResume, "a1", "a2"},
			{argTask, taskResume, "a1", argWhy, "x"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

func TestTaskReleaseCommand(t *testing.T) {
	t.Run("OA-12_release_drops_the_wait_on_a_canceled_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "follow-up", Shape: model.ShapePR,
				After: []model.TaskID{"a1"}}); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "")
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, argTask, taskRelease, "a2", flagReason, "a1 is obsolete")
		if code != cli.ExitOK || !strings.HasPrefix(out, "a2: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		task, err := st.Task(context.Background(), "a2")
		if err != nil || len(task.After) != 0 {
			t.Errorf("a2 after = %v %v, want none", task.After, err)
		}
	})
	t.Run("OA-12_drop_after_of_a_live_task_fails_and_keeps_the_wait", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "follow-up", Shape: model.ShapePR,
				After: []model.TaskID{"a1"}})
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := ownerRun(t, url, argTask, taskRelease, "a2", "--drop-after", "a1"); code != cli.ExitError ||
			!strings.Contains(errOut, "a1") {
			t.Errorf("exit %d, stderr %q; want 1 naming a1", code, errOut)
		}
		if task, err := st.Task(context.Background(), "a2"); err != nil || len(task.After) != 1 {
			t.Errorf("a2 after = %v %v, want the wait on a1", task.After, err)
		}
	})
	t.Run("OA-12_release_of_a_task_without_a_stranded_wait_fails", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, argTask, taskRelease, "a1"); code != cli.ExitError ||
			!strings.Contains(errOut, "a1") {
			t.Errorf("exit %d, stderr %q; want 1 naming the task", code, errOut)
		}
	})
	t.Run("OA-12_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskRelease}, {argTask, taskRelease, "a1", "a2"},
			{argTask, taskRelease, "a1", argWhy, "x"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

func TestTaskPriorityCommand(t *testing.T) {
	t.Run("OA-20_a_queued_task_takes_the_new_priority", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "second task", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, argTask, taskPriority, "a2", "high")
		if code != cli.ExitOK || !strings.HasPrefix(out, "a2: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if task, err := st.Task(context.Background(), "a2"); err != nil || task.Priority != model.PriorityHigh {
			t.Errorf("a2 priority = %q %v, want high", task.Priority, err)
		}
	})
	t.Run("OA-20_a_running_task_is_refused", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, argTask, taskPriority, "a1", "high"); code != cli.ExitError ||
			!strings.Contains(errOut, "a1") {
			t.Errorf("exit %d, stderr %q; want 1 naming the task", code, errOut)
		}
		if task, err := st.Task(context.Background(), "a1"); err != nil || task.Priority != model.PriorityNormal {
			t.Errorf("a1 priority = %q %v, want normal", task.Priority, err)
		}
	})
	t.Run("OA-20_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskPriority}, {argTask, taskPriority, "a1"},
			{argTask, taskPriority, "a1", "urgent"}, {argTask, taskPriority, "a1", "high", "x"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

func TestTaskScopeCommand(t *testing.T) {
	t.Run("SC-3_add_widens_the_running_task", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, argTask, taskScope, "a1", "--add", "docs/dev/", "--add", "cmd/**", "--reason", "follow-on files")
		if code != cli.ExitOK || !strings.HasPrefix(out, "a1: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		task, err := st.Task(context.Background(), "a1")
		if err != nil || !slices.Contains(task.AllowedPaths, "docs/dev/") || !slices.Contains(task.AllowedPaths, "cmd/**") {
			t.Errorf("a1 allowed_paths = %v %v, want both globs", task.AllowedPaths, err)
		}
	})
	t.Run("SC-3_an_invalid_glob_exits_2_and_changes_nothing", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		before, err := st.Task(context.Background(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := ownerRun(t, url, argTask, taskScope, "a1", "--add", "/etc/passwd"); code != cli.ExitUsage {
			t.Errorf("exit %d, stderr %q, want %d", code, errOut, cli.ExitUsage)
		}
		if after, err := st.Task(context.Background(), "a1"); err != nil || !slices.Equal(after.AllowedPaths, before.AllowedPaths) {
			t.Errorf("a1 allowed_paths = %v %v, want %v", after.AllowedPaths, err, before.AllowedPaths)
		}
	})
	t.Run("SC-3_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskScope}, {argTask, taskScope, "a1"}, {argTask, taskScope, "--add", "docs/"},
			{argTask, taskScope, "a1", "--add", "docs/", argExtra}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

func TestWaitCommand(t *testing.T) {
	t.Run("WA-2_wait_owner_prints_one_event_and_ends", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, "wait", "--owner", "--after", "0")
		want := " question_asked alpha a1 r1: "
		if code != cli.ExitOK || !strings.Contains(out, want) || strings.Count(out, "\n") != 1 {
			t.Errorf("wait: exit %d, stdout %q, stderr %q; want one line with %q", code, out, errOut, want)
		}
	})
	t.Run("unreachable_daemon_fails", func(t *testing.T) {
		srv := httptest.NewServer(nil)
		srv.Close()
		if code, _, _ := ownerRun(t, srv.URL, "wait"); code != cli.ExitError {
			t.Errorf("exit %d, want %d", code, cli.ExitError)
		}
	})
}

// fixOne is the fix task ID the hold tests share.
const fixOne = "fix1"

func TestTaskExpediteCommand(t *testing.T) {
	const why = "unblocks the release"
	t.Run("OA-32_a_queued_task_joins_the_fix_lane", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "lane waiter", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, argTask, taskExpedite, "a2", "--reason", why)
		if code != cli.ExitOK || !strings.HasPrefix(out, "a2: ") {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if task, err := st.Task(context.Background(), "a2"); err != nil || !task.FixLane {
			t.Errorf("a2 = lane %v %v, want the fix lane", task.FixLane, err)
		}
	})
	t.Run("OA-95_now_marks_the_task_to_start_now", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "lane waiter", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := ownerRun(t, url, argTask, taskExpedite, "a2", "--reason", why, "--now")
		if code != cli.ExitOK || !strings.Contains(out, "starts now") {
			t.Fatalf("exit %d, stdout %q, stderr %q; want the start now ack", code, out, errOut)
		}
		now, err := st.StartNowTasks(context.Background(), projAlpha)
		if task, rerr := st.Task(context.Background(), "a2"); err != nil || rerr != nil || !task.FixLane || !now["a2"] {
			t.Errorf("a2 = lane %v start now %v %v %v, want both", task.FixLane, now["a2"], err, rerr)
		}
	})
	t.Run("OA-32_a_running_task_is_refused", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, argTask, taskExpedite, "a1", "--reason", why); code != cli.ExitError ||
			!strings.Contains(errOut, "a1") {
			t.Errorf("exit %d, stderr %q; want 1 naming the task", code, errOut)
		}
		if task, err := st.Task(context.Background(), "a1"); err != nil || task.FixLane {
			t.Errorf("a1 = lane %v %v, want it unchanged", task.FixLane, err)
		}
	})
	t.Run("OA-32_a_missing_reason_is_refused", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "paused waiter", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := ownerRun(t, url, argTask, taskExpedite, "a2"); code != cli.ExitError ||
			!strings.Contains(errOut, "reason") {
			t.Errorf("exit %d, stderr %q; want 1 naming the reason", code, errOut)
		}
		if task, err := st.Task(context.Background(), "a2"); err != nil || task.FixLane {
			t.Errorf("a2 = lane %v %v, want it unchanged", task.FixLane, err)
		}
	})
	t.Run("OA-32_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskExpedite}, {argTask, taskExpedite, "--reason", why}, {argTask, taskExpedite, "a1", "a2", "--reason", why}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

// readyAt records a green ready verdict of PR 7 at a fixed head on task id, so a go can be asked for it.
func readyAt(ctx context.Context, tx *store.Tx, id model.TaskID) error {
	v := model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: 7, Head: "aaaaaaa1111111111111111111111111111111111",
		Summary: "waits for your go"}
	detail, attrs, err := v.Record()
	if err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: id, Detail: detail, Attrs: attrs})
	return err
}
