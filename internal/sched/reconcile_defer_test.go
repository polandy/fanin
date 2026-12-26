package sched

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// unreadTicks moves the clock one second at a time, appends an event before each reconcile call on the loop and
// returns how long it took until done reports true after a call; zero when it never did within limit.
func (h *harness) unreadTicks(limit time.Duration, done func(context.Context) bool) time.Duration {
	h.t.Helper()
	var took time.Duration
	h.onLoop(func(ctx context.Context) {
		for elapsed := time.Second; elapsed <= limit && took == 0; elapsed += time.Second {
			h.clk.Advance(time.Second)
			if err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventNotified, Project: projAlpha, Detail: "tick"})
				return err
			}); err != nil {
				h.t.Error(err)
				return
			}
			if err := h.s.reconcileAll(ctx); err != nil {
				h.t.Error(err)
				return
			}
			if done(ctx) {
				took = elapsed
			}
		}
	})
	return took
}

// see SCENARIOS WD-8
func TestReconcileDeferral(t *testing.T) {
	parallel(t)
	t.Run("WD-8_events_arriving_every_second_defer_the_pass_at_most_ReconcileMaxDefer", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.start()
		h.startOwner("a1")
		h.disarmTimers("a1", func(string) bool { return true })
		took := h.unreadTicks(ReconcileEvery+ReconcileMaxDefer+time.Minute, func(context.Context) bool {
			return len(h.events("a1", model.EventReconciled)) > 0
		})
		if took == 0 {
			t.Fatal("no repair while events keep arriving, want one within ReconcileMaxDefer")
		}
		if took < ReconcileEvery || took > ReconcileEvery+ReconcileMaxDefer+time.Second {
			t.Errorf("repair after %s, want between %s and %s", took, ReconcileEvery, ReconcileEvery+ReconcileMaxDefer)
		}
		if !h.logged(reconcileDeferredRan)() {
			t.Errorf("log lacks %q", reconcileDeferredRan)
		}
		if h.stats.ReconcileDeferrals() == 0 {
			t.Error("deferrals = 0, want each skipped pass counted")
		}
	})

	t.Run("WD-8_the_deferred_pass_leaves_a_task_with_a_live_turn_alone", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		r.unchecked.Store(true)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.disarmTimers("a1", gateTimer)
		reads := r.f.prReads()
		r.onLoop(func(context.Context) { r.s.busy["a1"] = turnRunning })
		took := r.unreadTicks(ReconcileEvery+ReconcileMaxDefer+time.Minute, func(context.Context) bool {
			return r.logged(reconcileDeferredRan)()
		})
		if took == 0 {
			t.Fatal("the deferred pass never ran")
		}
		if got := r.f.prReads(); got != reads {
			t.Errorf("PR reads = %d, want %d: a busy turn is not read again", got, reads)
		}
		if got := r.events("a1", model.EventReconciled); len(got) != 0 {
			t.Errorf("reconciled = %q, want none for a task with a live turn", got)
		}
	})
}
