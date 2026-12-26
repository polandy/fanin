package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// handedOver starts task a1, lets its first run time out and returns the spent run and the working second one.
func (h *harness) handedOver() (model.Run, model.Run) {
	h.t.Helper()
	h.start()
	first := h.startOwner("a1")
	h.idleOut(first)
	next := RunID("a1", 2)
	h.until(h.runIn(next, model.RunWorking))
	return h.run(first.ID), h.run(next)
}

// lateResult stores res as the late result of run.
func (h *harness) lateResult(run model.Run, res model.Result) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetLateResult(ctx, run.ID, res) })
}

func reconciledWith(h *harness, prefix string) func() bool {
	return func() bool {
		for _, d := range h.events("a1", model.EventReconciled) {
			if strings.HasPrefix(d, prefix) {
				return true
			}
		}
		return false
	}
}

// TestLateResult covers SCENARIOS WD-10: the reconciliation pass adopts a late result the task has no newer result for.
func TestLateResult(t *testing.T) {
	parallel(t)
	t.Run("WD-10_a_late_PR_result_is_adopted_and_gated", func(t *testing.T) {
		h := newHarness(t, testConfig())
		spent, cur := h.handedOver()
		h.lateResult(spent, donePR)
		h.advance(ReconcileEvery)
		h.until(h.taskIn("a1", model.TaskGating))
		got := h.run(cur.ID)
		if got.State != model.RunReported || got.Result == nil || got.Result.PR != prNumber {
			t.Errorf("current run = %s with result %+v, want reported with PR %d", got.State, got.Result, prNumber)
		}
		h.until(reconciledWith(h, ReconcileLateAdopted))
	})

	t.Run("WD-10_a_late_result_is_adopted_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		spent, _ := h.handedOver()
		h.lateResult(spent, donePR)
		h.advance(ReconcileEvery)
		h.until(h.taskIn("a1", model.TaskGating))
		h.advance(ReconcileEvery)
		n := 0
		for _, d := range h.events("a1", model.EventReconciled) {
			if strings.HasPrefix(d, ReconcileLateAdopted) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("adoptions = %d, want 1", n)
		}
	})

	t.Run("WD-10_a_second_late_report_of_another_kind_is_decided_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		spent, _ := h.handedOver()
		h.lateResult(spent, donePR)
		h.advance(ReconcileEvery)
		h.until(h.taskIn("a1", model.TaskGating))
		h.lateResult(spent, model.Result{Kind: model.ResultPushed, Branch: "feat/late"})
		h.advance(ReconcileEvery)
		h.until(reconciledWith(h, ReconcileLateSuperseded))
	})

	t.Run("WD-20_a_second_late_report_of_the_same_kind_is_refused_by_the_store", func(t *testing.T) {
		h := newHarness(t, testConfig())
		spent, _ := h.handedOver()
		h.lateResult(spent, donePR)
		err := h.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetLateResult(ctx, spent.ID, model.Result{Kind: model.ResultDonePR, PR: prNumber + 1})
		})
		if !errors.Is(err, store.ErrLateRecorded) {
			t.Errorf("second SetLateResult = %v, want ErrLateRecorded", err)
		}
	})

	t.Run("WD-10_a_late_result_with_a_newer_result_is_dropped", func(t *testing.T) {
		h := newHarness(t, testConfig())
		spent, cur := h.handedOver()
		newer := model.Result{Kind: model.ResultDonePR, PR: prNumber + 1}
		h.report(cur, newer)
		h.until(h.taskIn("a1", model.TaskGating))
		h.lateResult(spent, donePR)
		h.advance(ReconcileEvery)
		h.until(reconciledWith(h, ReconcileLateSuperseded))
		if got := h.run(cur.ID).Result; got == nil || got.PR != newer.PR {
			t.Errorf("current run result = %+v, want the newer PR %d kept", got, newer.PR)
		}
		if got := len(h.events("a1", model.EventResultReported)); got != 1 {
			t.Errorf("result_reported events = %d, want only the newer run's", got)
		}
	})

	t.Run("WD-10_a_late_pushed_branch_is_offered_to_the_current_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		spent, cur := h.handedOver()
		before := len(h.rt.sent(cur.Worker.Agent))
		h.lateResult(spent, model.Result{Kind: model.ResultPushed, Branch: "feat/late"})
		h.advance(ReconcileEvery)
		h.until(func() bool { return len(h.rt.sent(cur.Worker.Agent)) > before })
		if got := h.rt.sent(cur.Worker.Agent)[before]; !strings.Contains(got, "feat/late") {
			t.Errorf("nudge = %q, want it to offer the branch feat/late", got)
		}
		h.until(reconciledWith(h, ReconcileLateAdopted))
	})
}
