package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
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
