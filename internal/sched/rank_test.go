package sched

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func lowTask(task model.Task) model.Task {
	task.Priority = model.PriorityLow
	return task
}

// wantFirst starts the scheduler and expects only id to take the one slot.
func (h *harness) wantFirst(id model.TaskID, others ...model.TaskID) {
	h.t.Helper()
	h.start()
	h.until(h.runIn(RunID(id, 1), model.RunWorking))
	h.quiet()
	for _, o := range others {
		if runs := h.runs(o); len(runs) != 0 {
			h.t.Errorf("%s runs = %d, want none while %s holds the slot", o, len(runs), id)
		}
	}
}

func TestDispatchRank(t *testing.T) {
	parallel(t)
	t.Run("CH-42_a_low_task_starts_after_a_newer_normal_one", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(lowTask(ownerTask("a1")))
		h.clk.Advance(time.Minute)
		h.addTask(ownerTask("a2"))
		h.wantFirst("a2", "a1")
	})

	t.Run("CH-42_the_rank_orders_tasks_of_one_priority", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(ownerTask("a1"))
		h.addTask(ownerTask("a2"))
		h.addTask(ownerTask("a3"))
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.MoveTask(ctx, "a3", model.PlaceTop, "") })
		h.wantFirst("a3", "a1", "a2")
	})

	t.Run("CH-42_a_high_task_beats_a_better_ranked_normal_one", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(ownerTask("a1"))
		h.addTask(highTask(ownerTask("a2")))
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.MoveTask(ctx, "a1", model.PlaceTop, "") })
		h.wantFirst("a2", "a1")
	})

	t.Run("CH-42_an_open_pr_beats_a_better_ranked_task_of_the_same_priority", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(ownerTask("a1"))
		h.addTask(prTask("a2"))
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.MoveTask(ctx, "a1", model.PlaceTop, "") })
		h.wantFirst("a2", "a1")
	})

	t.Run("CH-42_a_blocked_top_task_does_not_hold_the_queue", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(ownerTask("a1"))
		blocked := ownerTask("a2")
		blocked.After = []model.TaskID{"a1"}
		h.addTask(blocked)
		h.addTask(ownerTask("a3"))
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.MoveTask(ctx, "a2", model.PlaceTop, "") })
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.MoveTask(ctx, "a3", model.PlaceBottom, "") })
		h.wantFirst("a1", "a2", "a3")
	})
}
