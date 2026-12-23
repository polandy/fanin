package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// strandedGate gates task a1 on a pending PR with its owner channel wired.
func strandedGate(t *testing.T) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	r := prRig(t, cfg, pendingPR())
	r.withOwner()
	r.start()
	run := r.startPR("a1", "")
	r.report(run, donePR)
	r.until(func() bool { return r.loopOf("a1").Gate != nil })
	return r
}

// failRepair makes the next gate repair of a1 a no-op again: nothing reads its gate, as when the repair has no effect.
func (r *mergeRig) failRepair(wait time.Duration) {
	r.t.Helper()
	r.strand()
	r.advance(wait)
}

// strand removes the gate timer of a1 once no gate read is left that could arm it again, with the progress check off.
func (r *mergeRig) strand() {
	r.t.Helper()
	r.uncheck()
	r.disarmTimers("a1", gateTimer)
}

// repairCount is the stored count of the reconcile repairs of reason on task id.
func (r *mergeRig) repairCount(id model.TaskID, reason string) int {
	r.t.Helper()
	for _, rep := range r.loopOf(id).Repairs {
		if rep.Reason == reason {
			return rep.N
		}
	}
	return 0
}

// see SCENARIOS WD-8
func TestUncheckWaitsForTheCheckInFlight(t *testing.T) {
	t.Run("WD-8_a_progress_check_in_flight_cannot_see_a_driver_the_test_removes_after_uncheck", func(t *testing.T) {
		r := strandedGate(t)
		r.settled()
		var found []string
		r.onViolation = func(v string) { found = append(found, v) }
		r.uncheck()
		release := make(chan struct{})
		r.holdCheck(func() { <-release })
		r.disarmTimers("a1", gateTimer)
		n := r.harness.waits.Load()
		close(release)
		r.until(func() bool { return r.harness.waits.Load() > n })
		if len(found) != 0 {
			t.Fatalf("violations = %q, want none after uncheck", found)
		}
	})
	t.Run("WD-8_disarmTimers_waits_for_the_progress_check_in_flight", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		h.settled()
		var found []string
		h.onLoop(func(context.Context) { h.onViolation = func(v string) { found = append(found, v) } })
		h.holdCheck(func() {
			for !h.unchecked.Load() {
				all, err := h.st.ArmedTimers(context.WithoutCancel(t.Context()))
				if err != nil || !slices.ContainsFunc(all, func(tm store.Timer) bool { return tm.TaskID == "a1" }) {
					return
				}
			}
		})
		h.disarmTimers("a1", func(string) bool { return true })
		n := h.waits.Load()
		h.until(func() bool { return h.waits.Load() > n })
		if len(found) != 0 {
			t.Fatalf("violations = %q, want none for timers the test disarmed", found)
		}
	})
}

func TestReconcileLoop(t *testing.T) {
	t.Run("WD-8_an_unwritable_repair_record_of_a_stranded_gate_fails_the_step_after_the_gate_read_started", func(t *testing.T) {
		r := strandedGate(t)
		r.uncheck()
		r.disarmTimers("a1", gateTimer)
		reads := r.f.prReads()
		r.fault("events", "INSERT")
		r.clk.Advance(ReconcileEvery)
		r.until(r.logged(stepFailed))
		r.until(func() bool { return r.f.prReads() > reads })
		if got := r.repairCount("a1", ReconcileNoGate); got != 0 {
			t.Fatalf("stored repairs = %d, want none while the store refuses the record", got)
		}
		if got := r.events("a1", model.EventReconciled); slices.Contains(got, ReconcileNoGate) {
			t.Errorf("reconciled = %q, want none while the store refuses the record", got)
		}
	})
	t.Run("WD-16_a_repair_without_effect_is_repaired_three_times_then_asks_the_owner_once", func(t *testing.T) {
		r := strandedGate(t)
		r.strand()
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcileNoGate)
		for _, wait := range []time.Duration{ReconcileBackoff[0], ReconcileBackoff[1]} {
			n := len(r.events("a1", model.EventReconciled))
			r.failRepair(wait)
			r.until(func() bool { return len(r.events("a1", model.EventReconciled)) > n })
		}
		if got := r.repairCount("a1", ReconcileNoGate); got != ReconcileMaxRepairs {
			t.Fatalf("stored repairs = %d, want %d", got, ReconcileMaxRepairs)
		}
		r.failRepair(ReconcileBackoff[2])
		r.until(func() bool { return len(r.events("a1", model.EventReconcileLoop)) == 1 })
		r.advance(ReconcileBackoff[2])
		r.advance(ReconcileBackoff[2])
		repairs := slices.DeleteFunc(r.events("a1", model.EventReconciled), func(d string) bool { return d != ReconcileNoGate })
		if len(repairs) != ReconcileMaxRepairs {
			t.Errorf("repairs = %d, want %d and no 4th", len(repairs), ReconcileMaxRepairs)
		}
		if got := r.events("a1", model.EventReconcileLoop); len(got) != 1 {
			t.Errorf("reconcile_loop events = %q, want exactly one", got)
		}
		if n := r.questionsOf("a1"); n != 1 {
			t.Errorf("open questions = %d, want exactly one", n)
		}
		if got := r.stats.ReconcileLoops(ReconcileNoGateCode); got != 1 {
			t.Errorf("reconcile loops {%s} = %d, want 1", ReconcileNoGateCode, got)
		}
	})

	t.Run("WD-16_a_real_event_of_the_task_restarts_the_count", func(t *testing.T) {
		r := strandedGate(t)
		r.strand()
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcileNoGate)
		r.until(func() bool { return r.repairCount("a1", ReconcileNoGate) == 1 })
		r.appendEvents(model.Event{Type: model.EventNotified, Project: projAlpha, TaskID: "a1", Detail: "real"})
		r.quiet()
		r.until(func() bool { return r.repairCount("a1", ReconcileNoGate) == 0 })
	})

	t.Run("WD-16_a_restart_keeps_the_count", func(t *testing.T) {
		r := strandedGate(t)
		r.strand()
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcileNoGate)
		r.until(func() bool { return r.repairCount("a1", ReconcileNoGate) == 1 })
		r.stop()
		r.restartWith(func(*fakeRuntime) {})
		r.quiet()
		if got := r.repairCount("a1", ReconcileNoGate); got != 1 {
			t.Errorf("repairs after the restart = %d, want 1", got)
		}
	})

	t.Run("WD-16_a_refused_escalation_leaves_the_count_and_is_asked_again", func(t *testing.T) {
		r := strandedGate(t)
		r.strand()
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcileNoGate)
		for _, wait := range []time.Duration{ReconcileBackoff[0], ReconcileBackoff[1]} {
			n := len(r.events("a1", model.EventReconciled))
			r.failRepair(wait)
			r.until(func() bool { return len(r.events("a1", model.EventReconciled)) > n })
		}
		r.fault("owner_questions", "INSERT")
		r.strand()
		r.clk.Advance(ReconcileBackoff[2]) // no quiet: the refused step holds the loop
		r.until(r.logged(stepFailed))
		if got := r.events("a1", model.EventReconcileLoop); len(got) != 0 {
			t.Errorf("reconcile_loop events = %q, want none while the store refuses the question", got)
		}
		r.clearFault("owner_questions", "INSERT")
		r.advance(RetryAfter)
		r.until(func() bool { return len(r.events("a1", model.EventReconcileLoop)) == 1 })
	})
}

// see SCENARIOS RP-43
func TestReconcileRefusedGateRepair(t *testing.T) {
	t.Run("RP-43_a_refused_gate_repair_writes_no_reconciled_and_the_pass_goes_on", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		var refuse atomic.Bool
		r.storeOpts = append(r.storeOpts, store.WithWriteHook(func(_ int, op string) error {
			if strings.Contains(op, "TakeLease") && refuse.CompareAndSwap(true, false) {
				return fmt.Errorf("%w: injected", store.ErrLeaseHeld)
			}
			return nil
		}))
		r.reopen()
		r.withOwner()
		r.start()
		second := pendingPR()
		second.Number, second.HeadBranch = prNumber+1, headBranch+"-2"
		r.f.answerFor(second)
		a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
		r.report(a1, donePR)
		r.report(a2, model.Result{Kind: model.ResultDonePR, PR: second.Number})
		r.until(func() bool { return r.loopOf("a1").Gate != nil && r.loopOf("a2").Gate != nil })
		r.uncheck()
		r.disarmTimers("a1", gateTimer)
		r.disarmTimers("a2", gateTimer)
		refuse.Store(true)
		r.clk.Advance(ReconcileEvery)
		r.until(func() bool {
			return slices.Contains(r.events("a2", model.EventReconciled), ReconcileNoGate) || r.logged(stepFailed)()
		})
		if r.logged(stepFailed)() {
			t.Fatal("the refused repair of a1 failed the step")
		}
		if refuse.Load() {
			t.Fatal("no lease was refused")
		}
		if got := r.events("a1", model.EventReconciled); slices.Contains(got, ReconcileNoGate) {
			t.Errorf("a1 reconciled = %q, want none for the refused repair", got)
		}
		if got := r.repairCount("a1", ReconcileNoGate); got != 0 {
			t.Errorf("a1 repairs = %d, want the refused one uncounted", got)
		}
		r.disarmTimers("a1", gateTimer)
		r.clk.Advance(ReconcileEvery)
		r.reconciled("a1", ReconcileNoGate)
	})
}
