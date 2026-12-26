package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
)

// see SCENARIOS OC-39
func TestReviewFailureDrivesTheGate(t *testing.T) {
	parallel(t)
	t.Run("OC-39_two_unreadable_reviews_then_a_good_one_end_green_without_a_question_or_a_reconcile_loop", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, forge.PR{}, greenAt(headFirst))
		rv.errs = []error{review.ErrUnreadable, review.ErrUnreadable}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		failures := r.failures()
		for i := 1; i <= 2; i++ {
			r.until(func() bool { return failures() == i })
			r.advance(gate.RetryInterval)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
		if got := r.events("a1", model.EventReconcileLoop); len(got) != 0 {
			t.Errorf("reconcile_loop events = %q, want none", got)
		}
		if got := r.stats.ReconcileLoops(ReconcileNoGateCode); got != 0 {
			t.Errorf("reconcile loops {%s} = %d, want 0", ReconcileNoGateCode, got)
		}
	})
}

func TestReviewFailureStoreFault(t *testing.T) {
	parallel(t)
	t.Run("OC-39_a_store_that_cannot_be_read_while_a_review_fails_is_reported_and_the_retry_still_runs", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, greenAt(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		rv.errs = []error{review.ErrUnreadable}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		r.advance(gate.RetryInterval)
		r.fault("events", "INSERT")
		close(rv.hold)
		r.until(r.logged(stepFailed))
		r.clearFault("events", "INSERT")
		r.advance(RetryAfter)
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

func TestReviewFailureEscalation(t *testing.T) {
	parallel(t)
	t.Run("OC-39_a_review_failing_beyond_the_bound_asks_one_question_naming_it_and_no_reconcile_loop", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst))
		r.withOwner()
		for range ReviewAttempts {
			rv.errs = append(rv.errs, review.ErrUnreadable)
		}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		failures := r.failures()
		for i := 1; i < ReviewAttempts; i++ {
			r.until(func() bool { return failures() == i })
			r.advance(gate.RetryInterval)
		}
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.advance(ReconcileBackoff[0])
		r.advance(ReconcileBackoff[1])
		if n := r.questionsOf("a1"); n != 1 {
			t.Errorf("open questions = %d, want one", n)
		}
		if q := r.stuckQuestion("a1").Question; !strings.Contains(q, "fanin review of head "+headFirst) {
			t.Errorf("question = %q, want it to name the review failure", q)
		}
		if got := r.events("a1", model.EventReconcileLoop); len(got) != 0 {
			t.Errorf("reconcile_loop events = %q, want none", got)
		}
		if got := r.stats.ReconcileLoops(ReconcileNoGateCode); got != 0 {
			t.Errorf("reconcile loops {%s} = %d, want 0", ReconcileNoGateCode, got)
		}
	})

	t.Run("OC-39_a_loop_over_a_failed_review_names_the_review_in_its_question", func(t *testing.T) {
		r := strandedGate(t)
		r.onLoop(func(context.Context) { r.s.reviewFails["a1"] = reviewFails{head: headFirst, n: 1} })
		r.disarmTimers("a1", gateTimer)
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcileNoGate)
		for _, wait := range []time.Duration{ReconcileBackoff[0], ReconcileBackoff[1]} {
			n := len(r.events("a1", model.EventReconciled))
			r.failRepair(wait)
			r.until(func() bool { return len(r.events("a1", model.EventReconciled)) > n })
		}
		r.failRepair(ReconcileBackoff[2])
		r.until(func() bool { return len(r.events("a1", model.EventReconcileLoop)) == 1 })
		if q := r.stuckQuestion("a1").Question; !strings.Contains(q, "fanin review failed 1 times") {
			t.Errorf("question = %q, want it to name the review failure", q)
		}
		if got := r.stats.ReconcileLoops(ReconcileNoGateCode); got != 1 {
			t.Errorf("reconcile loops {%s} = %d, want 1", ReconcileNoGateCode, got)
		}
	})

	t.Run("OC-39_a_review_lost_to_a_restart_runs_again_without_counting_a_try", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, greenAt(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		defer close(rv.hold)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		r.restart()
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(rv.reviewed()); got != 2 {
			t.Errorf("review runs = %d, want 2 (the lost one and one re-run)", got)
		}
		if got := r.loopOf("a1").ReviewFails; got != 0 {
			t.Errorf("counted review failures = %d, want 0", got)
		}
	})
}
