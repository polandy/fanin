package sched

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// strandedPostMerge merges a1 while the store refuses the hook's hold, so a1 stays post_merge without its merge.
func strandedPostMerge(t *testing.T) *mergeRig {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	r.withOwner()
	r.start()
	r.ready("a1", prNumber)
	r.fault("holds", "INSERT")
	r.goMerge("a1")
	r.until(r.logged("post-merge hook of a1"))
	if got := r.task("a1").State; got != model.TaskPostMerge {
		t.Fatalf("task = %s, want %s after the failed hook", got, model.TaskPostMerge)
	}
	return r
}

// strandedMergeError gives a1 its go while the store refuses the merge lock, so a1 stays gating with nothing in
// flight.
func strandedMergeError(t *testing.T) *mergeRig {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	r.start()
	r.ready("a1", prNumber)
	r.fault("project_locks", "INSERT")
	r.goMerge("a1")
	r.until(r.logged("take the merge lock of " + projAlpha))
	r.clearFault("project_locks", "INSERT")
	return r
}

// nextPass is the time the next reconciliation pass is due, read on the loop.
func (h *harness) nextPass() time.Time {
	h.t.Helper()
	var at time.Time
	h.onLoop(func(context.Context) { at = h.s.reconcileAt })
	return at
}

// see SCENARIOS WD-25
func TestReconcileDriver(t *testing.T) {
	parallel(t)
	t.Run("WD-25_a_running_task_whose_run_ended_gets_a_fresh_run_in_one_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.start()
		run := h.startOwner("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, run.ID, model.RunFailed, "pane closed by hand")
		})
		h.quiet()
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileNoRun)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.advance(ReconcileEvery)
		if got := h.stats.NoDriver(); got != 0 {
			t.Errorf("tasks without a driver = %d, want 0 after the repair", got)
		}
	})

	t.Run("WD-25_a_running_task_whose_pane_is_gone_hands_over_with_reason_lost", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventGone})
		h.closeFeed(run.Worker.Agent)
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileNoRun)
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.RolloverLost))
		h.until(h.runIn(run.ID, model.RunRolledOver))
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
	})

	t.Run("WD-25_a_running_task_whose_pane_is_gone_with_its_run_budget_spent_goes_to_the_owner", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventGone})
		h.closeFeed(run.Worker.Agent)
		h.advance(ReconcileEvery)
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := h.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail) {
			t.Errorf("task detail = %q, want the blocked detail of a spent budget", got)
		}
		if runs := h.runs("a1"); len(runs) != 1 {
			t.Errorf("runs = %d, want no fresh run past the budget", len(runs))
		}
	})

	t.Run("WD-25_a_post_merge_task_whose_PR_is_merged_runs_the_hook_and_ends_done", func(t *testing.T) {
		r := strandedPostMerge(t)
		r.clearFault("holds", "INSERT")
		r.f.answer(mergedPR())
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcilePostMerge)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.hr.calls(); len(got) != 1 {
			t.Errorf("hook runs = %d, want exactly one", len(got))
		}
	})

	t.Run("WD-25_a_post_merge_task_whose_PR_is_not_merged_gates_again_on_the_current_head", func(t *testing.T) {
		r := strandedPostMerge(t)
		r.clearFault("holds", "INSERT")
		r.f.answer(greenPR())
		reads := r.f.prReads()
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcilePostMerge)
		r.until(r.taskIn("a1", model.TaskGating))
		r.until(func() bool { return r.f.prReads() > reads+1 })
		if got := r.hr.calls(); len(got) != 0 {
			t.Errorf("hook runs = %d, want none for an unmerged PR", len(got))
		}
	})

	t.Run("WD-25_an_unreadable_PR_changes_nothing_and_the_next_pass_drives_the_task", func(t *testing.T) {
		r := strandedPostMerge(t)
		r.clearFault("holds", "INSERT")
		r.f.answer()
		r.f.errs = []error{forge.ErrNetwork}
		r.advance(ReconcileEvery)
		r.until(r.logged(reconcilePRUnread))
		r.quiet()
		if got := r.task("a1").State; got != model.TaskPostMerge {
			t.Errorf("task = %s, want it left %s", got, model.TaskPostMerge)
		}
		if got := r.events("a1", model.EventReconciled); slices.Contains(got, ReconcilePostMerge) {
			t.Errorf("reconciled = %q, want no repair on an unreadable PR", got)
		}
		if got := r.repairCount("a1", ReconcilePostMerge); got != 0 {
			t.Errorf("repairs = %d, want 0", got)
		}
		r.f.answer(mergedPR())
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcilePostMerge)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("WD-25_a_post_merge_repair_without_effect_asks_the_owner_exactly_once", func(t *testing.T) {
		r := strandedPostMerge(t)
		r.f.answer(mergedPR())
		// Each failed hook holds the project, so the clock steps on the failure, not on a marker the hold keeps unread.
		for i, wait := range []time.Duration{ReconcileEvery, ReconcileBackoff[0], ReconcileBackoff[1]} {
			r.clk.Advance(wait)
			r.until(func() bool { return strings.Count(r.logs.String(), "post-merge hook of a1") == i+2 })
		}
		if got := r.repairCount("a1", ReconcilePostMerge); got != ReconcileMaxRepairs {
			t.Fatalf("repairs = %d, want %d", got, ReconcileMaxRepairs)
		}
		r.clk.Advance(ReconcileBackoff[2])
		r.until(func() bool { return len(r.events("a1", model.EventReconcileLoop)) == 1 })
		r.advance(ReconcileBackoff[2])
		r.advance(ReconcileBackoff[2])
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want %s", got, model.TaskNeedsOwner)
		}
		if got := r.events("a1", model.EventReconcileLoop); len(got) != 1 {
			t.Errorf("reconcile_loop events = %q, want exactly one", got)
		}
		if n := r.questionsOf("a1"); n != 1 {
			t.Errorf("open questions = %d, want exactly one", n)
		}
		if got := r.stats.ReconcileLoops(ReconcilePostMergeCode); got != 1 {
			t.Errorf("reconcile loops {%s} = %d, want 1", ReconcilePostMergeCode, got)
		}
	})

	t.Run("WD-25_a_gating_task_idle_after_a_merge_error_reads_the_gate_and_merges", func(t *testing.T) {
		r := strandedMergeError(t)
		reads := r.f.prReads()
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcileMergeError)
		r.until(func() bool { return r.f.prReads() > reads })
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.log.all(); !slices.Equal(got, []string{merged42, "hook #42"}) {
			t.Errorf("merges = %v, want one merge and its hook", got)
		}
	})

	t.Run("WD-25_a_task_with_its_merge_in_flight_is_left_alone", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		release := r.blockHook()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(r.hr.in)
		reads := r.f.prReads()
		due := r.nextPass()
		r.advance(ReconcileEvery)
		if got := r.nextPass(); !got.After(due) {
			t.Fatalf("next pass due %v, want after %v: the pass did not run", got, due)
		}
		if got := r.repairCount("a1", ReconcilePostMerge); got != 0 {
			t.Errorf("repairs = %d, want 0 while the merge is in flight", got)
		}
		if got := r.events("a1", model.EventReconciled); len(got) != 0 {
			t.Errorf("reconciled = %q, want none", got)
		}
		if got := r.f.prReads(); got != reads {
			t.Errorf("PR reads = %d, want %d", got, reads)
		}
		release()
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("WD-25_the_invariant_names_a_task_a_pass_left_without_a_driver", func(t *testing.T) {
		r := strandedMergeError(t)
		var found []string
		r.onViolation = func(v string) { found = append(found, v) }
		r.onLoop(func(context.Context) {
			clear(r.s.errHold)
			r.s.reconcileAt = r.clk.Now().Add(time.Hour)
		})
		r.quiet()
		// The check sees a pass that left the gap: its due time moved and nothing drove the task.
		r.onLoop(func(ctx context.Context) {
			r.passAt = time.Time{}
			r.checkProgress(ctx)
		})
		if !slices.ContainsFunc(found, func(v string) bool { return strings.Contains(v, violationNoDriver) }) {
			t.Errorf("violations = %q, want one naming %q", found, violationNoDriver)
		}
	})
}
