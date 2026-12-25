package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/worktree"
)

const (
	// wipA1 is the branch a1's salvaged work is pushed to.
	wipA1 = WipBranchPrefix + "a1"
	// branchB is the pushed branch a running task and its owner replacement share.
	branchB = "feat/b"
	// replR1 is the owner's replacement task.
	replR1 = model.TaskID("r1")
	// whyReplace is the owner's cancel reason.
	whyReplace = "redo on the same branch"
)

var errPushRefused = errors.New("push refused")

// onlyReplacement is the one task the scope replacement of a1 queued.
func (r *mergeRig) onlyReplacement() model.Task {
	r.t.Helper()
	r.until(r.taskIn("a1", model.TaskCanceled))
	news := r.newTasks()
	if len(news) != 1 {
		r.t.Fatalf("new tasks = %+v, want one replacement", news)
	}
	return news[0]
}

// preparedFor lists the worktrees prepared on branch.
func (r *mergeRig) preparedFor(branch string) []worktree.Tree {
	r.t.Helper()
	r.wt.mu.Lock()
	defer r.wt.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(r.wt.trees), func(t worktree.Tree) bool { return t.Branch != branch })
}

// see SCENARIOS SC-26
func TestScopeReplacementKeepsTheLane(t *testing.T) {
	parallel(t)
	t.Run("SC-26_a_fix_lane_task_replaced_for_its_scope_keeps_the_lane_and_its_place_and_gains_no_wait", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, _, err := tx.EnterFixLane(ctx, "a1", true, model.FixCause{Key: "red"}, true)
			return err
		})
		seq := r.task("a1").FixLaneSeq
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: plainFiles})
		repl := r.onlyReplacement()
		if !repl.FixLane || repl.FixLaneSeq != seq {
			t.Errorf("replacement fix_lane %v seq %d, want the lane at a1's seq %d", repl.FixLane, repl.FixLaneSeq, seq)
		}
		if len(repl.After) != 0 {
			t.Errorf("replacement after = %v, want none: a1 waited on nothing", repl.After)
		}
	})
}

// see SCENARIOS SC-27
func TestScopeReplacementNarrows(t *testing.T) {
	parallel(t)
	t.Run("SC-27_the_replacement_takes_only_the_requested_files_the_run_changed", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.bw.mu.Lock()
		r.bw.changed = []string{readmeFile, scopeDir + "x.go"}
		r.bw.mu.Unlock()
		r.askScope(run, plainFiles)
		repl := r.onlyReplacement()
		if d := cmp.Diff(append(slices.Clone(widenBase), readmeFile), repl.AllowedPaths); d != "" {
			t.Errorf("replacement allowed_paths (-want +got):\n%s", d)
		}
	})
	cases := []struct {
		name    string
		changed []string
		err     error
	}{
		{name: "SC-27_a_run_that_changed_none_of_the_files", changed: []string{scopeDir + "x.go"}},
		{name: "SC-27_changes_that_cannot_be_read", err: errors.New("git diff failed")},
	}
	for _, tc := range cases {
		t.Run(tc.name+"_keeps_the_owner_question", func(t *testing.T) {
			r, run := replaceRig(t, widenConfig(), plainFiles, nil)
			r.bw.mu.Lock()
			r.bw.changed, r.bw.changedErr = tc.changed, tc.err
			r.bw.mu.Unlock()
			r.askScope(run, plainFiles)
			r.until(r.logged(ReplaceKeptLog))
			r.drained()
			q, err := r.st.OpenTaskQuestion(t.Context(), "a1")
			if err != nil || q.Kind != model.QuestionScope {
				t.Errorf("open question = %+v, %v; want the scope question", q, err)
			}
			if got := r.newTasks(); len(got) != 0 {
				t.Errorf("new tasks = %+v, want none", got)
			}
		})
	}
	t.Run("SC-27_a_push_refused_on_files_the_run_did_not_change_raises_the_scope_question", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.bw.mu.Lock()
		r.bw.changed = nil
		r.bw.mu.Unlock()
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: plainFiles})
		r.until(func() bool {
			q, err := r.st.OpenTaskQuestion(t.Context(), "a1")
			return err == nil && q.Kind == model.QuestionScope
		})
		if got := r.newTasks(); len(got) != 0 {
			t.Errorf("new tasks = %+v, want none", got)
		}
	})
}

// see SCENARIOS SP-36
func TestReplacementContinuesTheSalvagedWork(t *testing.T) {
	parallel(t)
	t.Run("SP-36_the_replaced_run's_work_is_pushed_to_a_wip_branch_before_the_replacement_starts_on_it", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		begin, release := r.bw.holdSalvage()
		r.askScope(run, plainFiles)
		repl := r.onlyReplacement()
		r.quiet()
		r.untilOff(func() bool {
			defer begin() // after a first check: the held push wakes no loop step
			return len(r.bw.salvaged()) == 1
		})
		r.quiet()
		r.quiet()
		if runs := r.runs(repl.ID); len(runs) != 0 {
			t.Errorf("replacement runs = %+v while the salvage runs, want none", runs)
		}
		release()
		r.until(r.runIn(RunID(repl.ID, 1), model.RunWorking))
		r.wt.mu.Lock()
		a1Tree := r.wt.trees[0].Path
		r.wt.mu.Unlock()
		if got := r.bw.salvaged()[0]; got.branch != wipA1 || got.tree != a1Tree {
			t.Errorf("salvage = %+v, want %s pushed to %s", got, a1Tree, wipA1)
		}
		if b := r.task(repl.ID).Branch; b != wipA1 {
			t.Errorf("replacement branch = %q, want %q", b, wipA1)
		}
		if trees := r.preparedFor(wipA1); len(trees) != 1 || !trees[0].Adopt {
			t.Errorf("worktrees on %s = %+v, want one adopted", wipA1, trees)
		}
	})
	t.Run("SP-36_a_failed_push_is_logged_and_the_replacement_starts_fresh", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.bw.mu.Lock()
		r.bw.salvageErr = errPushRefused
		r.bw.mu.Unlock()
		r.askScope(run, plainFiles)
		repl := r.onlyReplacement()
		r.until(r.logged(SalvageFailedLog))
		r.until(r.runIn(RunID(repl.ID, 1), model.RunWorking))
		if b := r.task(repl.ID).Branch; b != "" {
			t.Errorf("replacement branch = %q, want none", b)
		}
	})
	t.Run("SP-36_a_cancel_without_replacement_pushes_the_kept_worktree_to_wip", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.bw.mu.Lock()
		r.bw.pushed = true
		r.bw.mu.Unlock()
		if err := r.questions.(*owner.Service).Cancel(t.Context(), run.TaskID, "", whyReplace); err != nil {
			t.Fatal(err)
		}
		r.until(r.logged(SalvagedLog))
		if got := r.bw.salvaged(); len(got) != 1 || got[0].branch != wipA1 {
			t.Errorf("salvages = %+v, want one to %s", got, wipA1)
		}
	})
}

// see SCENARIOS SP-37
func TestReplacementWaitsForTheBranch(t *testing.T) {
	parallel(t)
	t.Run("SP-37_an_owner_replacement_on_a_running_task's_branch_waits_then_continues_its_work", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, func(a *model.Task) { a.Branch = branchB })
		r.bw.mu.Lock()
		r.bw.pushed = true
		r.bw.mu.Unlock()
		repl := ownerTask(replR1)
		repl.Branch = branchB
		r.addTask(repl)
		r.quiet()
		r.quiet()
		if got := r.task(replR1); got.State != model.TaskQueued || len(r.runs(replR1)) != 0 {
			t.Fatalf("r1 %s with runs %+v while a1 runs on %s, want it queued without a run", got.State,
				r.runs(replR1), branchB)
		}
		if err := r.questions.(*owner.Service).Cancel(t.Context(), run.TaskID, replR1, whyReplace); err != nil {
			t.Fatalf("cancel a1 for r1: %v", err)
		}
		r.until(r.runIn(RunID(replR1, 1), model.RunWorking))
		if got := r.bw.salvaged(); len(got) != 1 || got[0].branch != branchB {
			t.Errorf("salvages = %+v, want a1's work pushed to %s", got, branchB)
		}
		if b := r.task(replR1).Branch; b != branchB {
			t.Errorf("r1 branch = %q, want %q", b, branchB)
		}
	})
}

// see SCENARIOS SP-36
func TestReplacementWaitsForAnUnreadCancel(t *testing.T) {
	parallel(t)
	t.Run("SP-36_a_dispatch_before_the_cancel_is_read_does_not_start_the_replacement", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, func(a *model.Task) { a.Branch = branchB })
		repl := ownerTask(replR1)
		repl.Branch = branchB
		r.addTask(repl)
		r.quiet()

		var cancelErr, dispatchErr, runsErr error
		var early []model.Run
		r.onLoop(func(ctx context.Context) {
			cancelErr = r.questions.(*owner.Service).Cancel(ctx, run.TaskID, replR1, whyReplace)
			dispatchErr = r.s.dispatch(ctx)
			early, runsErr = r.st.Runs(ctx, replR1)
		})

		if err := errors.Join(cancelErr, dispatchErr, runsErr); err != nil {
			t.Fatalf("cancel a1 for r1, dispatch, read the runs: %v", err)
		}
		if len(early) != 0 {
			t.Fatalf("r1 runs %+v before a1's cancel is read, want none", early)
		}
		r.until(r.runIn(RunID(replR1, 1), model.RunWorking))
		if got := r.bw.salvaged(); len(got) != 1 || got[0].branch != branchB {
			t.Errorf("salvages = %+v, want a1's work pushed to %s", got, branchB)
		}
	})
}

// see SCENARIOS SP-36
func TestReplacementWaitsForACancelBetweenTheReads(t *testing.T) {
	parallel(t)
	t.Run("SP-36_a_cancel_committed_while_the_holders_are_read_still_holds_the_replacement", func(t *testing.T) {
		var armed atomic.Bool
		var cancel func()
		r, run := replaceRig(t, widenConfig(), plainFiles, func(a *model.Task) { a.Branch = branchB },
			store.WithReadHook(func(query string) error {
				if strings.Contains(query, "FROM tasks WHERE project") && armed.CompareAndSwap(true, false) {
					cancel()
				}
				return nil
			}))
		repl := ownerTask(replR1)
		repl.Branch = branchB
		r.addTask(repl)
		r.quiet()

		// The loop's store holds its one writer connection inside the hook, so the cancel takes a second handle.
		second := storetest.OpenFile(t, r.path, r.clk, nil)
		second.SetPhaser(phaser{stats: r.s.d.Stats})
		other := owner.New(second, nil, slog.New(slog.DiscardHandler))
		var cancelErr, waitErr, markErr error
		var waits bool
		r.onLoop(func(ctx context.Context) {
			cancel = func() { cancelErr = other.Cancel(ctx, run.TaskID, replR1, whyReplace) }
			armed.Store(true)
			waits, waitErr = r.s.branchWait(ctx, r.alpha(), r.task(replR1))
			// The second handle signals no change to the loop's store; this write does, as a real cancel would.
			markErr = r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventNotified, Project: projAlpha, Detail: markerDetail})
				return err
			})
		})

		if err := errors.Join(cancelErr, waitErr, markErr); err != nil {
			t.Fatalf("cancel a1 for r1 between the reads of branchWait: %v", err)
		}
		if armed.Load() {
			t.Fatal("branchWait never read the tasks, so a1 was not cancelled")
		}
		if !waits {
			t.Fatal("r1 may start although a1's cancel is unread, want it to wait")
		}
		r.until(r.runIn(RunID(replR1, 1), model.RunWorking))
		if got := r.bw.salvaged(); len(got) != 1 || got[0].branch != branchB {
			t.Errorf("salvages = %+v, want a1's work pushed to %s", got, branchB)
		}
	})
}

const (
	// branchA2 is the branch a second replaced task continues.
	branchA2 = "feat/a2"
	// unknownTask is a task id without a row.
	unknownTask = model.TaskID("gone")
	// hintPicked is the task the fake picker names.
	hintPicked = "picked work"
	// salvageEnded is the event that records the end of a salvage.
	salvageEnded = model.EventSalvageEnded
)

var errLive = errors.New("run files unreadable")

// liveFails is Files whose list of live runs cannot be read while fail is set.
type liveFails struct {
	Files
	fail *atomic.Bool
}

func (f liveFails) Live() ([]model.RunID, error) {
	if f.fail.Load() {
		return nil, errLive
	}
	return f.Files.Live()
}

// replaceNow queues repl and cancels each of olds for it between two steps of the loop, then runs after there.
func (r *mergeRig) replaceNow(repl model.Task, after func(context.Context) error, olds ...model.TaskID) {
	r.t.Helper()
	repl.Project, repl.Shape = projAlpha, model.ShapePR
	var err error
	r.onLoop(func(ctx context.Context) {
		err = r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error { return tx.CreateTask(ctx, repl) })
		for _, old := range olds {
			err = errors.Join(err, r.questions.(*owner.Service).Cancel(ctx, old, repl.ID, whyReplace))
		}
		if after != nil {
			err = errors.Join(err, after(ctx))
		}
	})
	if err != nil {
		r.t.Fatalf("replace %v by %s: %v", olds, repl.ID, err)
	}
}

// salvageCalls waits until n salvages were begun; a held one wakes no loop step.
func (r *mergeRig) salvageCalls(n int) {
	r.t.Helper()
	r.untilOff(func() bool { return len(r.bw.salvaged()) >= n })
}

// notStarted fails when r1 has a run after two full steps.
func (r *mergeRig) notStarted(while string) {
	r.t.Helper()
	r.quiet()
	r.quiet()
	if runs := r.runs(replR1); len(runs) != 0 {
		r.t.Fatalf("r1 runs = %+v while %s, want none", runs, while)
	}
}

// startsOn waits for r1's one worker and checks the branch it continues and that each of olds has one recorded end.
func (r *mergeRig) startsOn(branch string, olds ...model.TaskID) {
	r.t.Helper()
	r.until(r.runIn(RunID(replR1, 1), model.RunWorking))
	if got := r.task(replR1).Branch; got != branch {
		r.t.Errorf("r1 branch = %q, want %q", got, branch)
	}
	for _, old := range olds {
		if got := r.events(old, salvageEnded); len(got) != 1 {
			r.t.Errorf("salvage ends of %s = %q, want one", old, got)
		}
	}
}

// see SCENARIOS SP-42
func TestReplacementWaitsAcrossARestart(t *testing.T) {
	parallel(t)
	stops := []struct {
		name string
		stop func(r *mergeRig)
	}{
		{name: "a_stop_by_ctx", stop: func(r *mergeRig) { r.stop() }},
		{name: "a_graceful_stop", stop: func(r *mergeRig) {
			r.unchecked.Store(true)
			r.drainSw.Stop()
			if err := r.loopEnded(); err != nil {
				r.t.Fatalf("Run after the drain = %v, want nil", err)
			}
			r.drain()
			r.unchecked.Store(false)
			r.drainSw = nil
		}},
	}
	for _, tc := range stops {
		t.Run("SP-42_"+tc.name+"_during_the_salvage_keeps_the_replacement_waiting_and_salvages_again", func(t *testing.T) {
			r, run := replaceRig(t, widenConfig(), plainFiles, nil)
			r.stop()
			r.drainSw = drain.New()
			r.restartWith(func(rt *fakeRuntime) { r.bw.rt = rt })
			r.withOwner()
			begin, release := r.bw.holdSalvage()
			begin()
			r.replaceNow(ownerTask(replR1), nil, run.TaskID)
			r.salvageCalls(1)
			r.notStarted("the first daemon salvages")
			tc.stop(r)
			r.restartWith(func(rt *fakeRuntime) { r.bw.rt = rt })
			r.notStarted("the salvage was cut off")
			r.salvageCalls(2)
			if got := r.events(run.TaskID, salvageEnded); len(got) != 0 {
				t.Errorf("salvage ends = %q before the push answered, want none", got)
			}
			release()
			r.startsOn(wipA1, run.TaskID)
		})
	}
	t.Run("SP-42_a_salvage_that_cannot_start_after_a_restart_ends_the_wait", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		begin, _ := r.bw.holdSalvage()
		begin()
		r.replaceNow(ownerTask(replR1), nil, run.TaskID)
		r.salvageCalls(1)
		r.stop()
		var fail atomic.Bool
		fail.Store(true)
		r.files = liveFails{Files: r.files.(Files), fail: &fail}
		r.restartWith(func(rt *fakeRuntime) { r.bw.rt = rt })
		for range EventAttempts {
			if runs := r.runs(replR1); len(runs) != 0 {
				t.Fatalf("r1 runs = %+v before the salvage is given up, want none", runs)
			}
			r.clk.Advance(RetryAfter)
			r.onLoop(func(context.Context) {})
		}
		fail.Store(false)
		r.clk.Advance(RetryAfter)
		r.startsOn("", run.TaskID)
	})
}

// see SCENARIOS SP-42
func TestPickedReplacementWaits(t *testing.T) {
	parallel(t)
	t.Run("SP-42_a_cancel_during_the_pick_holds_the_picked_replacement", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		begin, release := r.bw.holdSalvage()
		begin()
		var cancelErr error
		cancel := sync.OnceFunc(func() {
			cancelErr = r.questions.(*owner.Service).Cancel(t.Context(), run.TaskID, replR1, whyReplace)
		})
		r.pk.mu.Lock()
		r.pk.res, r.pk.during = pick.Result{Task: hintPicked}, cancel
		r.pk.mu.Unlock()
		r.addTask(model.Task{ID: replR1, Title: "picked"})
		r.salvageCalls(1)
		r.onLoopUntil(func() bool { return r.pk.calls() == 1 && len(r.s.picking) == 0 })
		if cancelErr != nil {
			t.Fatalf("cancel a1 for r1 during the pick: %v", cancelErr)
		}
		r.notStarted("a1 is salvaged")
		release()
		r.startsOn(wipA1, run.TaskID)
	})
}

// see SCENARIOS SP-42
func TestReplacementOfTwoTasksWaitsForBoth(t *testing.T) {
	parallel(t)
	t.Run("SP-42_the_first_finished_salvage_does_not_free_the_replacement_of_two_tasks", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		a2 := ownerTask("a2")
		a2.Branch = branchA2
		r.addTask(a2)
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		wipA2 := WipBranchPrefix + "a2"
		gates := map[string]chan struct{}{wipA1: make(chan struct{}), wipA2: make(chan struct{})}
		r.bw.mu.Lock()
		r.bw.pushed, r.bw.atSalvage = true, func(ctx context.Context, branch string) {
			select {
			case <-gates[branch]:
			case <-ctx.Done():
			}
		}
		r.bw.mu.Unlock()
		r.replaceNow(ownerTask(replR1), nil, run.TaskID, "a2")
		r.salvageCalls(2)
		close(gates[wipA1])
		r.until(r.logged(SalvagedLog))
		r.notStarted("a2 is still salvaged")
		close(gates[wipA2])
		r.startsOn(wipA1, run.TaskID, "a2")
	})
}

// see SCENARIOS SP-42
func TestSupersedeAfterACancelWaits(t *testing.T) {
	parallel(t)
	cases := []struct {
		name, branch string
		pushes       []string
	}{
		{name: "holds_the_replacement_which_continues_the_wip_branch", pushes: []string{wipA1}},
		{name: "pushes_again_to_the_branch_the_replacement_continues", branch: branchB, pushes: []string{wipA1, branchB}},
	}
	for _, tc := range cases {
		t.Run("SP-42_a_supersede_during_the_salvage_of_a_plain_cancel_"+tc.name, func(t *testing.T) {
			r, run := replaceRig(t, widenConfig(), plainFiles, func(a *model.Task) { a.Branch = tc.branch })
			begin, release := r.bw.holdSalvage()
			begin()
			if err := r.questions.(*owner.Service).Cancel(t.Context(), run.TaskID, "", whyReplace); err != nil {
				t.Fatal(err)
			}
			r.salvageCalls(1)
			repl := ownerTask(replR1)
			repl.Branch = tc.branch
			r.replaceNow(repl, func(ctx context.Context) error {
				return r.questions.(*owner.Service).Supersede(ctx, run.TaskID, replR1, whyReplace)
			})
			r.notStarted("a1 is salvaged")
			release()
			r.startsOn(tc.pushes[len(tc.pushes)-1], run.TaskID)
			var pushes []string
			for _, w := range r.bw.salvaged() {
				pushes = append(pushes, w.branch)
			}
			if d := cmp.Diff(tc.pushes, pushes); d != "" {
				t.Errorf("salvage branches (-want +got):\n%s", d)
			}
		})
	}
	t.Run("SP-42_a_replacement_of_the_replacement_waits_and_continues_the_work", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		begin, release := r.bw.holdSalvage()
		begin()
		r.replaceNow(ownerTask("r0"), nil, run.TaskID)
		r.salvageCalls(1)
		r.replaceNow(ownerTask(replR1), nil, "r0")
		r.notStarted("a1 is salvaged")
		release()
		r.startsOn(wipA1, run.TaskID)
	})
}

// see SCENARIOS SP-42
func TestFailedSalvageFreesTheReplacement(t *testing.T) {
	parallel(t)
	t.Run("SP-42_a_cancel_event_quarantined_over_unreadable_run_files_frees_the_replacement", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		var fail atomic.Bool
		fail.Store(true)
		r.onLoop(func(context.Context) { r.s.d.Files = liveFails{Files: r.files.(Files), fail: &fail} })
		r.replaceNow(ownerTask(replR1), nil, run.TaskID)
		for range EventAttempts - 1 {
			r.clk.Advance(RetryAfter)
			r.onLoop(func(context.Context) {})
		}
		r.until(r.hasEvent(run.TaskID, model.EventQuarantined))
		fail.Store(false)
		r.clk.Advance(RetryAfter)
		r.quiet()
		if len(r.runs(replR1)) == 0 {
			t.Fatal("r1 has no run after a1's cancel was quarantined, want it started")
		}
		r.startsOn("", run.TaskID)
	})
	quarantines := []struct {
		name string
		old  model.TaskID
		ends int
	}{
		{name: "after_the_work_was_pushed_keeps_the_one_end", old: "a1", ends: 1},
		{name: "of_a_task_without_a_run_records_no_end", old: "b1"},
	}
	for _, tc := range quarantines {
		t.Run("SP-42_a_quarantined_cancel_"+tc.name, func(t *testing.T) {
			var armed atomic.Bool
			r, _ := replaceRig(t, widenConfig(), plainFiles, nil, store.WithReadHook(func(q string) error {
				if armed.Load() && strings.Contains(q, "WHERE duplicate_of") {
					return errLive
				}
				return nil
			}))
			r.bw.mu.Lock()
			r.bw.pushed = true
			r.bw.mu.Unlock()
			r.replaceNow(ownerTask(replR1), func(context.Context) error {
				armed.Store(true)
				return nil
			}, tc.old)
			r.until(func() bool { return len(r.events(tc.old, salvageEnded)) >= tc.ends })
			for range EventAttempts - 1 {
				r.clk.Advance(RetryAfter)
				r.onLoop(func(context.Context) {})
			}
			r.until(r.hasEvent(tc.old, model.EventQuarantined))
			armed.Store(false)
			ends := r.events(tc.old, salvageEnded)
			if len(ends) != tc.ends {
				t.Errorf("salvage ends of %s = %q, want %d", tc.old, ends, tc.ends)
			}
			for _, end := range ends {
				if !strings.Contains(end, SalvagePushedDetail+wipA1) {
					t.Errorf("salvage end = %q, want the push to %s", end, wipA1)
				}
			}
		})
	}
	t.Run("SP-42_a_quarantined_cancel_of_an_unknown_task_is_no_error", func(t *testing.T) {
		r, _ := replaceRig(t, widenConfig(), plainFiles, nil)
		var err error
		r.onLoop(func(ctx context.Context) {
			end := r.s.quarantinedSalvage(ctx, model.Event{Type: model.EventTaskCancelled, Project: projAlpha,
				TaskID: unknownTask}, errLive)
			err = r.st.Transition(ctx, end)
		})
		if err != nil {
			t.Errorf("quarantinedSalvage = %v, want nil", err)
		}
	})
	fails := []struct {
		name string
		at   func(context.Context, string)
	}{
		{name: "a_refused_push"},
		{name: "a_panic_in_the_push", at: func(context.Context, string) { panic("salvage") }},
	}
	for _, tc := range fails {
		t.Run("SP-42_"+tc.name+"_frees_the_replacement", func(t *testing.T) {
			r, run := replaceRig(t, widenConfig(), plainFiles, nil)
			r.bw.mu.Lock()
			r.bw.salvageErr, r.bw.atSalvage = errPushRefused, tc.at
			r.bw.mu.Unlock()
			r.replaceNow(ownerTask(replR1), nil, run.TaskID)
			r.until(r.logged(SalvageFailedLog))
			r.startsOn("", run.TaskID)
		})
	}
	t.Run("SP-42_an_end_the_store_cannot_record_is_salvaged_again", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		begin, release := r.bw.holdSalvage()
		begin()
		r.replaceNow(ownerTask(replR1), nil, run.TaskID)
		r.salvageCalls(1)
		r.quiet()
		r.sqlOnLoop(`CREATE TRIGGER fault_branch BEFORE UPDATE OF branch ON tasks BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		release()
		r.until(r.logged(stepFailed))
		if runs := r.runs(replR1); len(runs) != 0 {
			t.Fatalf("r1 runs = %+v without a recorded end, want none", runs)
		}
		r.sqlOnLoop(`DROP TRIGGER fault_branch`)
		r.clk.Advance(RetryAfter)
		r.startsOn(wipA1, run.TaskID)
		if got := r.bw.salvaged(); len(got) != 2 {
			t.Errorf("salvages = %+v, want two", got)
		}
	})
}

// see SCENARIOS SP-42
func TestReplacementDispatchInTheCancelStep(t *testing.T) {
	parallel(t)
	// dispatched replaces old by r1, dispatches in the same loop turn and returns r1's runs.
	dispatched := func(r *mergeRig, old model.TaskID) (runs []model.Run) {
		r.replaceNow(ownerTask(replR1), func(ctx context.Context) error {
			err := r.s.dispatch(ctx)
			var rerr error
			runs, rerr = r.st.Runs(ctx, replR1)
			return errors.Join(err, rerr)
		}, old)
		return runs
	}
	t.Run("SP-42_a_replacement_without_a_branch_waits_for_an_unread_cancel", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.bw.mu.Lock()
		r.bw.pushed = true
		r.bw.mu.Unlock()
		if runs := dispatched(r, run.TaskID); len(runs) != 0 {
			t.Fatalf("r1 runs = %+v before a1's cancel is read, want none", runs)
		}
		r.startsOn(wipA1, run.TaskID)
	})
	t.Run("SP-42_a_replaced_task_without_a_run_holds_nothing", func(t *testing.T) {
		r, _ := replaceRig(t, widenConfig(), plainFiles, nil)
		if runs := dispatched(r, "b1"); len(runs) != 1 {
			t.Fatalf("r1 runs = %+v in the first dispatch, want one", runs)
		}
		r.startsOn("")
	})
}

// see SCENARIOS SP-42
func TestOwedSalvageAndTheReaper(t *testing.T) {
	parallel(t)
	// cutOff cancels a1 without a replacement, stops the scheduler during the salvage and returns the push's release.
	cutOff := func(t *testing.T) (*mergeRig, model.Run, func()) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		begin, release := r.bw.holdSalvage()
		begin()
		if err := r.questions.(*owner.Service).Cancel(t.Context(), run.TaskID, "", whyReplace); err != nil {
			t.Fatal(err)
		}
		r.salvageCalls(1)
		r.quiet()
		r.stop()
		return r, run, release
	}
	restart := func(r *mergeRig) { r.restartWith(func(rt *fakeRuntime) { r.bw.rt = rt }) }
	t.Run("SP-42_the_reaper_keeps_the_worktree_until_the_resumed_salvage_ended", func(t *testing.T) {
		r, run, release := cutOff(t)
		restart(r)
		r.salvageCalls(2)
		r.advance(ReconcileEvery)
		if got := r.wt.removedAll(); len(got) != 0 {
			t.Errorf("removed = %v while a1 is salvaged, want none", got)
		}
		release()
		r.until(r.hasEvent(run.TaskID, salvageEnded))
		r.advance(ReconcileEvery)
		if got := r.wt.removedAll(); len(got) == 0 {
			t.Error("removed nothing after the salvage ended, want a1's worktree")
		}
	})
	t.Run("SP-42_a_worktree_the_reaper_already_failed_on_is_not_salvaged_again", func(t *testing.T) {
		r, _, release := cutOff(t)
		release()
		r.wt.setDirty()
		r.sql(`UPDATE resources SET last_error = 'dirty' WHERE kind = '` + string(model.ResourceWorktree) + `'`)
		restart(r)
		r.advance(ReconcileEvery)
		r.noBackground()
		if got := r.bw.salvaged(); len(got) != 1 {
			t.Errorf("salvages = %+v, want only the one before the restart", got)
		}
	})
	t.Run("SP-42_an_open_worktree_of_an_unknown_task_holds_nothing", func(t *testing.T) {
		r, _ := replaceRig(t, widenConfig(), plainFiles, nil)
		registerRes(t, r.st, model.ResourceWorktree, removerFixDir, unknownTask)
		r.advance(ReconcileEvery)
		r.startOwner(replR1)
	})
}

// see SCENARIOS SP-42
func TestUnreadableSalvageIsNoVerdict(t *testing.T) {
	parallel(t)
	errRead := errors.New("injected read fault")
	// faulted replaces a1 by r1 on branch and runs fn on the loop, before the cancel is read, while reads of query fail.
	faulted := func(t *testing.T, branch, query string, fn func(context.Context, *mergeRig) error) (*mergeRig, error) {
		var armed atomic.Bool
		r, run := replaceRig(t, widenConfig(), plainFiles, func(a *model.Task) { a.Branch = branch },
			store.WithReadHook(func(q string) error {
				if armed.Load() && strings.Contains(q, query) {
					return errRead
				}
				return nil
			}))
		repl := ownerTask(replR1)
		repl.Branch = branch
		var err error
		r.replaceNow(repl, func(ctx context.Context) error {
			armed.Store(true)
			defer armed.Store(false)
			err = fn(ctx, r)
			return nil
		}, run.TaskID)
		return r, err
	}
	cases := []struct{ name, branch, query string }{
		{name: "the_replaced_tasks", query: "WITH RECURSIVE replaced"},
		{name: "the_cancel_event", query: "FROM events e WHERE e.task_id"},
		{name: "the_runs", query: "FROM runs"},
		{name: "the_open_worktrees", query: "FROM resources"},
		{name: "the_branch_holders", branch: branchB, query: "FROM tasks WHERE project"},
	}
	for _, tc := range cases {
		t.Run("SP-42_unreadable_"+tc.name+"_are_an_error", func(t *testing.T) {
			_, err := faulted(t, tc.branch, tc.query, func(ctx context.Context, r *mergeRig) error {
				_, err := r.s.branchWait(ctx, r.alpha(), r.task(replR1))
				return err
			})
			if !errors.Is(err, errRead) {
				t.Errorf("branchWait = %v, want the read error", err)
			}
		})
	}
	for _, tc := range []struct{ name, query string }{
		{name: "task", query: "FROM tasks WHERE id"},
		{name: "runs", query: "FROM runs WHERE task_id"},
	} {
		t.Run("SP-42_a_reaper_that_cannot_read_the_"+tc.name+"_leaves_the_salvage_owed", func(t *testing.T) {
			r, err := faulted(t, "", tc.query, func(ctx context.Context, r *mergeRig) error {
				r.bw.mu.Lock()
				r.bw.pushed = true
				r.bw.mu.Unlock()
				before := r.s.reapScans
				r.s.reap(ctx)
				if r.s.reapScans == before {
					return errors.New("the reaper looked at no resource")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			r.startsOn(wipA1, "a1")
			if got := r.bw.salvaged(); len(got) != 1 {
				t.Errorf("salvages = %+v, want one", got)
			}
		})
	}
	t.Run("SP-42_an_unreadable_wait_after_the_pick_starts_nothing", func(t *testing.T) {
		r, err := faulted(t, "", "WITH RECURSIVE replaced", func(ctx context.Context, r *mergeRig) error {
			r.s.picked(ctx, r.alpha(), replR1, 1, pick.Result{Task: hintPicked}, nil)
			runs, err := r.st.Runs(ctx, replR1)
			if err == nil && len(runs) != 0 {
				err = errors.New("r1 was started")
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if !r.logged(stepFailed)() {
			t.Error("the failed read was not reported as a failed step")
		}
	})
}
