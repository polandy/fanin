package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	wordsProject = "quill"
	wordsTask    = model.TaskID("quill-1")
	wordsTitle   = "Add export"
	wordsBase    = "main"
	secondTitle  = "second"
	verbMerge41  = "Merge #41"
	askMerge41   = "Merge quill #41?"
	verbCancel   = "Cancel task"
	askCancel    = "Cancel quill-1?"
	askReplace   = "Cancel quill-1 and replace it with quill-9?"
	nothingWaits = "Nothing waits for it."
)

func wordsWaiters(n int) []waiter {
	var out []waiter
	for i := range n {
		id := model.TaskID("quill-" + string(rune('2'+i)))
		out = append(out, waiter{Task: model.Task{ID: id, Project: wordsProject}, Direct: true, Cascaded: true, Freed: true})
	}
	return out
}

func TestConfirmWords(t *testing.T) {
	task := func(pr int) confirmTask {
		return confirmTask{Task: model.Task{ID: wordsTask, Project: wordsProject, Title: wordsTitle}, OpenPR: pr,
			Base: wordsBase, ClosesPR: pr > 0}
	}
	goC := model.Confirmation{Action: model.ConfirmGo, Task: wordsTask}
	cancel := model.Confirmation{Action: model.ConfirmCancel, Task: wordsTask}
	cascade, replace := cancel, cancel
	cascade.Cascade, replace.Replacement = true, "quill-9"
	const cancelled = "quill-1 (Add export) is cancelled."
	const none = "No task is cancelled or replaced."
	asking := task(41)
	asking.Questions = true
	noBase := task(41)
	noBase.Base = ""
	kept := task(41)
	kept.ClosesPR = false
	// Two waiters of which one only waits through the other.
	chain := wordsWaiters(2)
	chain[1].Direct, chain[1].Freed = false, false

	for _, tc := range []struct {
		name   string
		c      model.Confirmation
		task   confirmTask
		deps   []waiter
		hasRun bool
		want   confirmText
	}{
		{"UT-16 a go with a pull request and two dependents", goC, task(41), wordsWaiters(2), false, confirmText{
			Title: askMerge41, Verb: verbMerge41, Effects: []string{
				"Pull request quill #41 merges into main.", "2 tasks that wait for it can start.", none}}},
		{"UT-16 a go without a pull request", goC, task(0), nil, false, confirmText{
			Title: "Merge quill-1?", Verb: "Merge", Effects: []string{"quill-1 merges.", none}}},
		{"UT-16 a go counts only the tasks that wait for it directly", goC, task(41), chain, false, confirmText{
			Title: askMerge41, Verb: verbMerge41, Effects: []string{
				"Pull request quill #41 merges into main.", "1 task that waits for it can start.", none}}},
		{"UT-16 a go whose base branch is not read yet", goC, noBase, nil, false, confirmText{
			Title: askMerge41, Verb: verbMerge41, Effects: []string{
				"Pull request quill #41 merges into its base branch.", none}}},
		{"UT-16 a cascade cancel of a running task with a pull request and five dependents", cascade, asking,
			wordsWaiters(5), true, confirmText{Title: "Cancel quill-1 and the 5 tasks that wait for it?",
				Verb: "Cancel 6 tasks", Danger: true, Effects: []string{cancelled, "Its worker is stopped.",
					"Its pull request #41 is closed; its branch is kept.", "Its open questions are closed.",
					"The 5 tasks that wait for it are cancelled too."}}},
		{"UT-16 a replacement cancel with and without dependents: with", replace, task(0), wordsWaiters(2), false,
			confirmText{Title: askReplace, Verb: verbCancel, Danger: true,
				Effects: []string{cancelled,
					"quill-9 takes its place: the 2 tasks that wait for it wait for quill-9 instead."}}},
		{"UT-16 a replacement cancel with and without dependents: without", replace, task(0), nil, false,
			confirmText{Title: askReplace, Verb: verbCancel, Danger: true,
				Effects: []string{cancelled, "quill-9 takes its place. Nothing waits for it."}}},
		{"UT-16 a plain cancel with and without dependents: with", cancel, task(0), wordsWaiters(3), false,
			confirmText{Title: askCancel, Verb: verbCancel, Danger: true, Effects: []string{cancelled,
				"The 3 tasks that wait for it stay in the queue and no longer wait for it."}}},
		{"UT-16 a plain cancel with and without dependents: without", cancel, task(0), nil, false,
			confirmText{Title: askCancel, Verb: verbCancel, Danger: true,
				Effects: []string{cancelled, nothingWaits}}},
		{"UT-16 singular forms: plain", cancel, task(0), wordsWaiters(1), false, confirmText{Title: askCancel,
			Verb: verbCancel, Danger: true, Effects: []string{cancelled,
				"The 1 task that waits for it stays in the queue and no longer waits for it."}}},
		{"UT-16 singular forms: cascade", cascade, task(0), wordsWaiters(1), false, confirmText{
			Title: "Cancel quill-1 and the 1 task that waits for it?", Verb: "Cancel 2 tasks", Danger: true,
			Effects: []string{cancelled, "The 1 task that waits for it is cancelled too."}}},
		{"UT-16 singular forms: replacement", replace, task(0), wordsWaiters(1), false, confirmText{
			Title: askReplace, Verb: verbCancel, Danger: true,
			Effects: []string{cancelled,
				"quill-9 takes its place: the 1 task that waits for it waits for quill-9 instead."}}},
		{"UT-16 a cascade without dependents reads as a plain cancel", cascade, task(0), nil, false, confirmText{
			Title: askCancel, Verb: verbCancel, Danger: true,
			Effects: []string{cancelled, nothingWaits}}},
		{"UT-16 a queued task has no worker line and no pull request line", cancel, task(0), nil, false, confirmText{
			Title: askCancel, Verb: verbCancel, Danger: true,
			Effects: []string{cancelled, nothingWaits}}},
		{"UT-16 a pull request the cancel leaves open has no line", cancel, kept, nil, false, confirmText{
			Title: askCancel, Verb: verbCancel, Danger: true,
			Effects: []string{cancelled, nothingWaits}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, confirmWords(tc.c, tc.task, tc.deps, tc.hasRun)); diff != "" {
				t.Errorf("confirmWords (-want +got):\n%s", diff)
			}
		})
	}
}

// seedWaiters adds a PR, a live run and three waiters to t1: t2 and, through it, t3 of alpha, and w1 of beta.
func (e *confirmEnv) seedWaiters(t *testing.T) {
	t.Helper()
	detail, attrs, err := model.GateVerdict{State: model.VerdictGreen, PR: 41, Summary: "ok", At: t0}.Record()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		for _, task := range []model.Task{
			{ID: "t2", Project: projAlpha, Title: secondTitle, After: []model.TaskID{"t1"}},
			{ID: "t3", Project: projAlpha, Title: "third", After: []model.TaskID{"t2"}},
			{ID: "w1", Project: projBeta, Title: "far", After: []model.TaskID{"t1"}},
		} {
			task.Shape = model.ShapePR
			e.clk.Advance(1)
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "t1-run-1", TaskID: "t1", Number: 1, State: model.RunStarting}); err != nil {
			return err
		}
		if err := tx.SetGateRecord(ctx, model.GateRecord{TaskID: "t1", Phase: model.AllGatePhases[0], Since: t0,
			ReadAt: t0, Reading: model.GateReading{BaseBranch: wordsBase}}); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "t1",
			Detail: detail, Attrs: attrs})
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConfirmationsCarryTheirEffects(t *testing.T) {
	t.Run("UT-16 the answer, the list and the snapshot serve the same words", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		e.seedWaiters(t)
		asked, err := e.owner().RequestCancel(context.Background(), "t1", "", "", true)
		if err != nil {
			t.Fatalf("RequestCancel: %v", err)
		}
		want := wire.Confirmation{ID: asked.ID, Action: string(model.ConfirmCancel), Task: "t1", ExpiresAt: asked.ExpiresAt,
			RequestedAt: asked.RequestedAt, RequestedBy: string(model.ConfirmOriginAPI), Status: string(model.ConfirmPending),
			Reason: owner.DefaultCancelReason, Cascade: true, Project: projAlpha, TaskTitle: confirmTitle, PR: 41,
			Title: "Cancel t1 and the 3 tasks that wait for it?", Verb: "Cancel 4 tasks", Danger: true,
			Effects: []string{"t1 (build) is cancelled.", "Its worker is stopped.",
				"Its pull request #41 is closed; its branch is kept.", "The 3 tasks that wait for it are cancelled too."},
			Dependents: []wire.ConfirmationDependent{{ID: "t2", Title: secondTitle, Project: projAlpha},
				{ID: "t3", Title: "third", Project: projAlpha}, {ID: "w1", Title: "far", Project: projBeta}}}
		answer := asked
		answer.Created = nil
		if diff := cmp.Diff(want, answer); diff != "" {
			t.Errorf("202 answer (-want +got):\n%s", diff)
		}
		list, err := e.owner().Confirmations(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]wire.Confirmation{want}, list.Confirmations); diff != "" {
			t.Errorf("list (-want +got):\n%s", diff)
		}
		var snap wire.Snapshot
		r := e.read(t, snapshotPath, ownerToken)
		if err := json.Unmarshal(r.Body, &snap); err != nil {
			t.Fatalf("snapshot %d: %v", r.StatusCode, err)
		}
		if diff := cmp.Diff([]wire.Confirmation{want}, snap.Confirmations); diff != "" {
			t.Errorf("snapshot (-want +got):\n%s", diff)
		}
	})
	t.Run("UT-16 a wait on a broken superseded chain keeps the other dependents and the answer", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			for _, task := range []model.Task{
				{ID: "c1", Project: projAlpha, Title: "loop"},
				{ID: "c2", Project: projAlpha, Title: "back"},
				{ID: "t2", Project: projAlpha, Title: secondTitle, After: []model.TaskID{"t1"}},
				{ID: "t4", Project: projAlpha, Title: "lost", After: []model.TaskID{"c1"}},
			} {
				task.Shape = model.ShapePR
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			for _, pair := range [][2]model.TaskID{{"c1", "c2"}, {"c2", "c1"}} {
				if err := tx.SetTaskState(ctx, pair[0], model.TaskCanceled, ""); err != nil {
					return err
				}
				if err := tx.SetTaskSupersededBy(ctx, pair[0], pair[1]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		got, err := e.owner().RequestGo(context.Background(), "t1")
		if err != nil {
			t.Fatalf("RequestGo: %v", err)
		}
		want := []wire.ConfirmationDependent{{ID: "t2", Title: secondTitle, Project: projAlpha}}
		if diff := cmp.Diff(want, got.Dependents); diff != "" {
			t.Errorf("dependents (-want +got):\n%s", diff)
		}
	})
	t.Run("UT-16 an unreadable dependents read fails the request with 500; no confirmation is served without its effects",
		func(t *testing.T) {
			e := newConfirmEnv(t, confirmToken)
			reg := NewRegistry()
			RegisterBuiltins(reg)
			h, err := New(Config{Source: noOpenTasks{e.st}, OwnerToken: ownerToken, ConfirmToken: confirmToken,
				Clock: e.clk, Registry: reg, Projects: fixed(configured), Owner: owner.New(e.st, &recordingDeliverer{}, nil)})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			c := client.New(srv.URL, ownerToken, nil)
			var apiErr *client.Error
			if _, err := c.RequestGo(context.Background(), "t1"); !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError {
				t.Errorf("go = %v, want 500", err)
			}
			if got, err := c.Confirmations(context.Background()); !errors.As(err, &apiErr) ||
				apiErr.Status != http.StatusInternalServerError || len(got.Confirmations) != 0 {
				t.Errorf("list = %v %v, want 500 and none", got, err)
			}
		})
}

// noOpenTasks is a store whose open tasks, and so the dependents, cannot be read.
type noOpenTasks struct{ *store.Store }

func (noOpenTasks) OpenTasks(context.Context) ([]model.Task, error) { return nil, errDiskGone }

func TestConfirmationPullRequest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		other model.Task
		line  bool
	}{
		{"UT-16 the PR the task was queued with is closed by the cancel", model.Task{ID: "o1"}, true},
		{"UT-16 a PR another open task holds stays open", model.Task{ID: "o1", PR: 41}, false},
		{"UT-16 the same PR number in another project keeps no PR open", model.Task{ID: "o1", PR: 41, Project: projBeta},
			true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newConfirmEnv(t, confirmToken)
			if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				for _, task := range []model.Task{{ID: "p1", PR: 41}, tc.other} {
					task.Title, task.Shape = "continued", model.ShapePR
					if task.Project == "" {
						task.Project = projAlpha
					}
					if err := tx.CreateTask(ctx, task); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			got, err := e.owner().RequestCancel(context.Background(), "p1", "", "", false)
			if err != nil {
				t.Fatalf("RequestCancel: %v", err)
			}
			if got.PR != 41 || slices.Contains(got.Effects, "Its pull request #41 is closed; its branch is kept.") != tc.line {
				t.Errorf("pr %d effects %q, want pr 41 and the closing line: %t", got.PR, got.Effects, tc.line)
			}
		})
	}
}

// finish walks a new task of alpha to done, with a passed post-merge hook when verified.
func finish(ctx context.Context, tx *store.Tx, id model.TaskID, verified bool) error {
	if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "earlier", Shape: model.ShapePR}); err != nil {
		return err
	}
	for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge, model.TaskDone} {
		if err := tx.SetTaskState(ctx, id, st, ""); err != nil {
			return err
		}
	}
	types := []model.EventType{model.EventMerged}
	if verified {
		types = append(types, model.EventHookFinished)
	}
	for _, typ := range types {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: id}); err != nil {
			return err
		}
	}
	return nil
}

func TestConfirmationGoCountsFreedWaiters(t *testing.T) {
	const freed = "1 task that waits for it can start."
	for _, tc := range []struct {
		name   string
		waiter model.Task
		line   bool
	}{
		{"UT-16 a waiter with no other wait can start", model.Task{After: []model.TaskID{"t1"}}, true},
		{"UT-16 a waiter whose other wait is done can start", model.Task{After: []model.TaskID{"t1", "d1"}}, true},
		{"UT-16 a waiter with a second open wait cannot start", model.Task{After: []model.TaskID{"t1", "o1"}}, false},
		{"UT-16 a verified wait is not freed by the merge",
			model.Task{After: []model.TaskID{"t1"}, AfterVerified: []model.TaskID{"t1"}}, false},
		{"UT-16 a wait for the start is not freed by the merge",
			model.Task{After: []model.TaskID{"t1"}, AfterStarted: []model.TaskID{"t1"}}, false},
		{"UT-16 a waiter whose other verified wait passed its hook can start",
			model.Task{After: []model.TaskID{"t1", "v1"}, AfterVerified: []model.TaskID{"v1"}}, true},
		{"UT-16 a waiter whose other verified wait has no passed hook cannot start",
			model.Task{After: []model.TaskID{"t1", "d1"}, AfterVerified: []model.TaskID{"d1"}}, false},
		{"UT-16 a waiter whose other wait names no task cannot start",
			model.Task{After: []model.TaskID{"t1", missingTask}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newConfirmEnv(t, confirmToken)
			if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				if err := finish(ctx, tx, "d1", false); err != nil {
					return err
				}
				if err := finish(ctx, tx, "v1", true); err != nil {
					return err
				}
				open := model.Task{ID: "o1", Project: projAlpha, Title: "unmet", Shape: model.ShapePR}
				if err := tx.CreateTask(ctx, open); err != nil {
					return err
				}
				w := tc.waiter
				w.ID, w.Project, w.Title, w.Shape = "w1", projAlpha, waitsTitle, model.ShapePR
				return tx.CreateTask(ctx, w)
			}); err != nil {
				t.Fatal(err)
			}
			got, err := e.owner().RequestGo(context.Background(), "t1")
			if err != nil {
				t.Fatalf("RequestGo: %v", err)
			}
			if slices.Contains(got.Effects, freed) != tc.line {
				t.Errorf("effects %q, want the waiter counted: %t", got.Effects, tc.line)
			}
		})
	}
}

func TestConfirmationWiring(t *testing.T) {
	const closing = "Its pull request #41 is closed; its branch is kept."
	t.Run("UT-16 a project that closes no PRs on cancel has no closing line", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken, func(c *Config) { c.ClosesPRs = func(string) bool { return false } })
		e.seedWaiters(t)
		got, err := e.owner().RequestCancel(context.Background(), "t1", "", "", false)
		if err != nil {
			t.Fatalf("RequestCancel: %v", err)
		}
		if got.PR != 41 || slices.Contains(got.Effects, closing) {
			t.Errorf("pr %d effects %q, want pr 41 without the closing line", got.PR, got.Effects)
		}
	})
	t.Run("UT-16 an open question of the task is named by the served confirmation", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q1", TaskID: "t1",
				Project: projAlpha, Question: "merge it?", Options: []model.Option{{Label: decisionYes}, {Label: "no"}}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		got, err := e.owner().RequestCancel(context.Background(), "t1", "", "", false)
		if err != nil {
			t.Fatalf("RequestCancel: %v", err)
		}
		if !slices.Contains(got.Effects, "Its open questions are closed.") {
			t.Errorf("effects %q, want the open questions line", got.Effects)
		}
	})
}
