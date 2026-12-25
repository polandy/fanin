package sched

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// whichWay is the decision a blocked worker of these tests asks for.
const whichWay = "which way?"

// unobservedA1 is the violation of a1 whose observer a test removes for good (SCENARIOS WD-16).
var unobservedA1 = fmt.Sprintf("task a1 (%s): %s", model.TaskNeedsOwner, violationUnwatched)

// blockedOwner starts PR task a1 with an owner channel and has its worker block, so a1 waits on its stuck question.
func blockedOwner(t *testing.T) (*mergeRig, model.Run, model.OwnerQuestion) {
	t.Helper()
	r := prRig(t, mergeConfig())
	r.withOwner()
	r.start()
	run := r.startPR("a1", "")
	r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: whichWay})
	r.until(r.taskIn("a1", model.TaskNeedsOwner))
	return r, run, r.stuckQuestion("a1")
}

// closeQuestion closes question id as fanin would, without moving its task.
func (h *harness) closeQuestion(id string) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.AnswerQuestion(ctx, id, "closed elsewhere", model.AnsweredByFanin)
	})
}

// askedAgain waits for an open stuck question of a1 other than old and returns it.
func (h *harness) askedAgain(old model.OwnerQuestion) model.OwnerQuestion {
	h.t.Helper()
	var q model.OwnerQuestion
	h.until(func() bool {
		qs := slices.DeleteFunc(h.openQuestions(), func(o model.OwnerQuestion) bool { return o.TaskID != "a1" || o.ID == old.ID })
		if len(qs) == 0 {
			return false
		}
		q = qs[0]
		return true
	})
	return q
}

// see SCENARIOS OA-51
func TestNeedsOwnerAlwaysAsked(t *testing.T) {
	parallel(t)
	t.Run("OA-51_a_done_pr_while_needs_owner_closes_the_question_and_gates", func(t *testing.T) {
		r, run, _ := blockedOwner(t)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.log.all(); !slices.Contains(got, merged42) {
			t.Errorf("merges = %v, want #42 merged", got)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none once the PR merged", n)
		}
	})

	t.Run("OA-51_after_a_restart_a_late_done_pr_gates_the_needs_owner_task", func(t *testing.T) {
		r, run, _ := blockedOwner(t)
		r.stop()
		r.reopen()
		r.withOwner()
		r.start()
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.log.all(); !slices.Contains(got, merged42) {
			t.Errorf("merges = %v, want #42 merged", got)
		}
	})

	t.Run("OA-51_a_needs_owner_task_whose_last_question_closes_is_asked_again", func(t *testing.T) {
		r, _, old := blockedOwner(t)
		r.onLoop(func(context.Context) { r.s.reconcileAt = r.clk.Now().Add(ReconcileEvery) }) // only the close asks
		r.closeQuestion(old.ID)
		q := r.askedAgain(old)
		r.checkStuck(q, worked, "a1 is needs_owner: blocked a1-1: which way?")
		r.quiet()
		if n := r.questionsOf("a1"); n != 1 {
			t.Errorf("open questions = %d, want exactly one", n)
		}
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want it left %s", got, model.TaskNeedsOwner)
		}
		r.noSilentOwner()
	})

	t.Run("OA-51_WD-8_the_pass_asks_a_needs_owner_task_whose_other_repair_waits", func(t *testing.T) {
		r, run, old := blockedOwner(t)
		r.unchecked.Store(true)
		r.fault("owner_questions", "INSERT")
		r.closeQuestion(old.ID)
		r.quiet()
		r.clearFault("owner_questions", "INSERT")
		r.onLoop(func(context.Context) {
			r.s.unwatch(run.ID)
			r.s.repairs["a1"] = []store.Repair{{Reason: ReconcileUnwatched, N: ReconcileMaxRepairs,
				At: r.clk.Now(), Looped: true}}
			r.onViolation = func(v string) {
				if v != unobservedA1 {
					t.Errorf("progress invariant: %s", v)
				}
			}
			before := r.s.reconcileAt
			r.beforeCheck = func() { // the check starts in the turn of the pass that asks again
				if r.s.reconcileAt.After(before) {
					r.unchecked.Store(false)
					r.beforeCheck = nil
				}
			}
		})
		r.quiet() // a loop turn before the pass sees a1 unasked on purpose
		r.advance(ReconcileEvery)
		r.askedAgain(old)
		r.quiet()
		r.onLoop(func(context.Context) {}) // a fully checked turn after the pass
		if r.unchecked.Load() {
			t.Fatal("progress check still off after the pass, want it on from the pass's turn")
		}
		r.noSilentOwner()
	})
}
