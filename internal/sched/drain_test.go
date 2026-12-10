package sched

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// testDrainTimeout bounds the drain of the tests well below every lease term, so no lease expires first.
const testDrainTimeout = 5 * time.Minute

// daemonEvents returns the details of every event of typ, with or without a task.
func (h *harness) daemonEvents(typ model.EventType) []model.Event {
	h.t.Helper()
	evs, err := h.st.EventsAfter(h.t.Context(), 0, 10000)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

// loopEnded steps the loop until Run returns and gives its error.
func (h *harness) loopEnded() error {
	h.t.Helper()
	for {
		select {
		case <-h.waiting:
		case err := <-h.done:
			h.cancel()
			h.cancel = nil
			return err
		}
	}
}

// see SCENARIOS RP-16
func TestDrainRefusesNewWork(t *testing.T) {
	t.Run("RP-16_in_drain_a_finished_run_takes_no_gate_lease", func(t *testing.T) {
		r, _ := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.drainSw = drain.New()
		r.start()
		run := r.startPR("a1", "")
		r.unchecked.Store(true)
		r.drainSw.Start()
		r.until(func() bool { return len(r.daemonEvents(model.EventDrainStarted)) == 1 })
		r.report(run, donePR)
		// The refusal is the positive signal: drain holds the event for the next start, so no marker passes it.
		r.until(func() bool { return r.s.Refused() > 0 })
		if ls := r.leases(); len(ls) != 0 {
			t.Errorf("leases in drain = %+v, want none", ls)
		}
		if r.hasEvent("a1", model.EventGateVerdict)() {
			t.Error("a gate verdict was read in drain")
		}
		if !r.logged(DrainRefusedLog)() {
			t.Errorf("log lacks %q", DrainRefusedLog)
		}
		if n := len(r.daemonEvents(model.EventDrainStarted)); n != 1 {
			t.Errorf("drain_started events = %d, want 1", n)
		}
	})

	t.Run("RP-35_a_drain_hold_gives_its_counted_attempt_back", func(t *testing.T) {
		r, _ := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.drainSw = drain.New()
		r.start()
		run := r.startPR("a1", "")
		r.unchecked.Store(true)
		r.drainSw.Start()
		r.until(func() bool { return len(r.daemonEvents(model.EventDrainStarted)) == 1 })
		r.report(run, donePR)
		r.until(func() bool { return r.s.Refused() >= 2 })
		if got := r.failureRows(); len(got) > 1 {
			t.Errorf("event_failures = %v, want at most the one attempt in flight", got)
		}
		for _, n := range r.failureRows() {
			if n > 1 {
				t.Errorf("event_failures attempts = %d, want the held retries not to accumulate", n)
			}
		}
		if got := r.events("a1", model.EventQuarantined); len(got) != 0 {
			t.Errorf("quarantine events = %q, want none for a held event", got)
		}
	})

	t.Run("RP-16_in_drain_a_reported_head_is_not_tidied", func(t *testing.T) {
		r := prRig(t, mergeConfig(), badHead(), greenPR())
		hy := &fakeHygiene{}
		r.hygiene = hy
		r.drainSw = drain.New()
		r.start()
		run := r.startPR("a1", "")
		r.unchecked.Store(true)
		r.drainSw.Start()
		r.until(func() bool { return len(r.daemonEvents(model.EventDrainStarted)) == 1 })
		r.report(run, donePR)
		r.until(func() bool { return r.s.Refused() > 0 })
		if got := hy.tidied(); len(got) != 0 {
			t.Errorf("tidied heads in drain = %v, want none", got)
		}
	})

	t.Run("RP-16_in_drain_a_queued_task_spawns_no_worker", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.drainSw.Start()
		h.start()
		h.unchecked.Store(true)
		h.addTask(ownerTask("a1"))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("runs in drain = %d, want 0", len(runs))
		}
		if got := h.task("a1").State; got != model.TaskQueued {
			t.Errorf("task state = %s, want %s", got, model.TaskQueued)
		}
	})
}

// see SCENARIOS RP-17
func TestDrainStopWaitsForActivity(t *testing.T) {
	t.Run("RP-17_a_stop_during_a_review_lets_it_post_before_the_loop_ends", func(t *testing.T) {
		release := make(chan struct{})
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		stuck := &stuckReviewer{next: rv, in: make(chan struct{}, 1), release: release}
		r.reviewer = stuck
		r.drainSw = drain.New()
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(stuck.in)
		r.unchecked.Store(true)
		r.drainSw.Stop()
		r.until(func() bool { return len(r.daemonEvents(model.EventDrainStarted)) == 1 })
		r.quiet()
		if n := len(r.leases()); n != 1 {
			t.Fatalf("leases while the review runs = %d, want 1", n)
		}
		close(release)
		if err := r.loopEnded(); err != nil {
			t.Fatalf("Run after the drain = %v, want nil", err)
		}
		if !r.hasEvent("a1", model.EventReviewPosted)() {
			t.Error("the review did not post before the loop stopped")
		}
		if cut := r.daemonEvents(model.EventActivityCut); len(cut) != 0 {
			t.Errorf("cut events = %+v, want none", cut)
		}
	})

	t.Run("RP-17_a_stop_with_nothing_in_flight_ends_the_loop_at_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.start()
		h.drainSw.Stop()
		if err := h.loopEnded(); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	})
}

// see SCENARIOS RP-18
func TestDrainDeadlineCuts(t *testing.T) {
	t.Run("RP-18_the_deadline_cancels_a_review_and_records_it_as_cut", func(t *testing.T) {
		release := released(t)
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		stuck := &stuckReviewer{next: rv, in: make(chan struct{}, 1), release: release}
		r.reviewer = stuck
		r.cfg.DrainTimeout = config.Duration(testDrainTimeout)
		r.drainSw = drain.New()
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(stuck.in)
		r.unchecked.Store(true)
		r.drainSw.Stop()
		r.until(func() bool { return len(r.daemonEvents(model.EventDrainStarted)) == 1 })
		r.quiet()
		r.clk.Advance(testDrainTimeout)
		if err := r.loopEnded(); err != nil {
			t.Fatalf("Run after the deadline = %v, want nil", err)
		}
		cut := r.daemonEvents(model.EventActivityCut)
		if len(cut) != 1 || cut[0].TaskID != "a1" || !strings.Contains(cut[0].Detail, string(model.LeaseReview)) {
			t.Fatalf("cut events = %+v, want one review of a1", cut)
		}
		if r.hasEvent("a1", model.EventReviewPosted)() {
			t.Error("a cut review posted")
		}
	})
}

// see SCENARIOS RP-18
func TestDrainDeadlineBeforeStart(t *testing.T) {
	for i := range 20 {
		t.Run(fmt.Sprintf("RP-18_the_deadline_is_set_before_drain_started_%d", i), func(t *testing.T) {
			r := newMergeRig(t, mergeConfig())
			var armed, early atomic.Bool
			r.storeOpts = []store.Option{store.WithWriteHook(func(_ int, op string) error {
				if armed.Load() && strings.Contains(op, string(model.EventDrainStarted)) {
					early.Store(!r.s.drainUntil.IsZero())
				}
				return nil
			})}
			r.reopen()
			r.drainSw = drain.New()
			r.drainSw.Stop()
			armed.Store(true)
			r.start()
			// The stop ends the loop on its own; loopEnded waits for that instead of racing the exit.
			if err := r.loopEnded(); err != nil {
				t.Fatalf("Run after the stop = %v, want nil", err)
			}
			if n := len(r.daemonEvents(model.EventDrainStarted)); n != 1 {
				t.Fatalf("drain_started events = %d, want 1", n)
			}
			if !early.Load() {
				t.Fatal("drain_started was written before the drain deadline was set")
			}
		})
	}
}

// see SCENARIOS DP-13
func TestDrainCancelStartsWorkAgain(t *testing.T) {
	t.Run("DP-13_a_queued_task_spawns_once_the_drain_is_canceled", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.drainSw.Start()
		h.start()
		h.unchecked.Store(true)
		h.addTask(ownerTask("a1"))
		h.until(func() bool { return len(h.daemonEvents(model.EventDrainStarted)) == 1 })
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Fatalf("runs in drain = %d, want 0", len(runs))
		}
		if _, err := h.drainSw.Cancel(); err != nil {
			t.Fatal(err)
		}
		h.until(func() bool { return len(h.runs("a1")) == 1 })
	})
	t.Run("DP-13_a_second_drain_after_a_cancel_records_drain_started_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.start()
		h.drainSw.Start()
		h.until(func() bool { return len(h.daemonEvents(model.EventDrainStarted)) == 1 })
		if _, err := h.drainSw.Cancel(); err != nil {
			t.Fatal(err)
		}
		h.quiet()
		h.drainSw.Start()
		h.until(func() bool { return len(h.daemonEvents(model.EventDrainStarted)) == 2 })
	})
}
