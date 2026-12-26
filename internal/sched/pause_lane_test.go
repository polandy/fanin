package sched

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// fixOwnerTask is an expedited fix-lane owner task.
func fixOwnerTask(id model.TaskID) model.Task {
	task := ownerTask(id)
	task.FixLane = true
	return task
}

// pausedWithLane requests a pause and queues normal task a1 and fix-lane tasks f1, f2, then starts the loop.
func pausedWithLane(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t, testConfig())
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.RequestPause(ctx, projAlpha)
		return err
	})
	h.addTask(ownerTask("a1"))
	h.addTask(fixOwnerTask("f1"))
	h.addTask(fixOwnerTask("f2"))
	h.start()
	h.until(h.runIn(RunID("f1", 1), model.RunWorking))
	return h
}

func (h *harness) stillStopped() {
	h.t.Helper()
	h.quiet()
	stopped, err := h.st.Stopped(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	if !slices.Contains(stopped, projAlpha) {
		h.t.Errorf("stopped projects = %v, want %s still paused", stopped, projAlpha)
	}
	if runs := h.runs("a1"); len(runs) != 0 {
		h.t.Errorf("normal task runs = %v, want none under the pause", runs)
	}
}

// see SCENARIOS FP-20
func TestPauseFixLane(t *testing.T) {
	parallel(t)
	t.Run("FP-20_a_paused_project_starts_only_its_expedited_task_one_at_a_time", func(t *testing.T) {
		h := pausedWithLane(t)
		h.stillStopped()
		if runs := h.runs("f2"); len(runs) != 0 {
			t.Errorf("second fix task runs = %v, want none while f1 runs", runs)
		}
		h.merge("f1")
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.merge("f2")
		h.stillStopped()
	})

	t.Run("FP-20_a_parked_expedited_task_does_not_lift_the_pause", func(t *testing.T) {
		h := pausedWithLane(t)
		h.report(h.run(RunID("f1", 1)), model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: "which way"})
		h.until(h.taskIn("f1", model.TaskNeedsOwner))
		h.stillStopped()
	})
}
