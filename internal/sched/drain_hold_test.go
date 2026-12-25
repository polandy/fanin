package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
)

// heldRun is the run whose verify keeps the drain of these tests in the verify hold.
const heldRun = "other-run"

// hold counts a verify of heldRun and starts the drain, which then holds; end ends that verify.
func (h *harness) hold() (end func()) {
	h.t.Helper()
	end, err := h.drainSw.BeginVerify(heldRun)
	if err != nil {
		h.t.Fatal(err)
	}
	h.drainSw.Start()
	if stage, _ := h.drainSw.Status(); stage != drain.StageVerifyHold {
		h.t.Fatalf("stage = %q, want %q", stage, drain.StageVerifyHold)
	}
	return end
}

// see SCENARIOS RP-53
func TestVerifyHoldRefusesNoWork(t *testing.T) {
	parallel(t)
	t.Run("RP-53_in_the_hold_a_review_takes_its_lease", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		stuck := &stuckReviewer{next: rv, in: make(chan struct{}, 1), release: released(t)}
		r.reviewer = stuck
		r.drainSw = drain.New()
		r.start()
		run := r.startPR("a1", "")
		r.hold()
		r.report(run, donePR)
		r.await(stuck.in)
		var kinds []model.LeaseKind
		for _, l := range r.leases() {
			kinds = append(kinds, l.Kind)
		}
		if len(kinds) != 1 || kinds[0] != model.LeaseReview {
			t.Errorf("leases in the hold = %v, want the review's", kinds)
		}
		if r.s.Refused() != 0 || len(r.daemonEvents(model.EventDrainStarted)) != 0 {
			t.Errorf("in the hold %d refusals and %d drain_started events, want none", r.s.Refused(),
				len(r.daemonEvents(model.EventDrainStarted)))
		}
	})

	t.Run("RP-53_in_the_hold_a_queued_task_spawns_its_worker", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.start()
		h.hold()
		h.startOwner("a1")
		if !h.hasEvent("a1", model.EventRunStarted)() {
			t.Error("no run_started in the hold")
		}
	})
}

// see SCENARIOS RP-54
func TestVerifyHoldBecomesTheDrain(t *testing.T) {
	parallel(t)
	t.Run("RP-54_after_the_last_verify_a_new_lease_is_refused_and_drain_started_is_recorded_once", func(t *testing.T) {
		r, _ := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.drainSw = drain.New()
		r.start()
		run := r.startPR("a1", "")
		r.unchecked.Store(true)
		end := r.hold()
		r.quiet()
		if n := len(r.daemonEvents(model.EventDrainStarted)); n != 0 {
			t.Fatalf("drain_started events in the hold = %d, want 0", n)
		}
		end()
		r.until(func() bool { return len(r.daemonEvents(model.EventDrainStarted)) == 1 })
		r.report(run, donePR)
		r.until(func() bool { return r.s.Refused() > 0 })
		if !r.logged(DrainRefusedLog)() {
			t.Errorf("log lacks %q", DrainRefusedLog)
		}
		if r.hasEvent("a1", model.EventReviewPosted)() {
			t.Error("a review posted in the full drain")
		}
		if n := len(r.daemonEvents(model.EventDrainStarted)); n != 1 {
			t.Errorf("drain_started events = %d, want 1", n)
		}
	})
}

// see SCENARIOS RP-57
func TestStopInTheVerifyHoldEndsRun(t *testing.T) {
	parallel(t)
	t.Run("RP-57_a_stop_in_the_hold_ends_the_loop", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.start()
		h.hold()
		h.quiet()
		h.unchecked.Store(true)
		h.drainSw.Stop()
		if err := h.loopEnded(); err != nil {
			t.Fatalf("Run after the stop = %v, want nil", err)
		}
		if n := len(h.daemonEvents(model.EventDrainStarted)); n != 1 {
			t.Errorf("drain_started events = %d, want 1", n)
		}
	})
}
