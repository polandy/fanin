package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestOneLiveRunPerTask(t *testing.T) {
	parallel(t)
	t.Run("SP-31_a_second_start_for_a_task_with_a_working_run_ends_the_first", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskQueued, "requeued while its run works")
		})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		var live []model.RunID
		for _, r := range h.runs("a1") {
			if !r.State.Terminal() {
				live = append(live, r.ID)
			}
		}
		if len(live) != 1 || live[0] != RunID("a1", 2) {
			t.Errorf("live runs of a1 = %v, want only %s", live, RunID("a1", 2))
		}
		if got := h.run(RunID("a1", 1)); got.State != model.RunCanceled {
			t.Errorf("first run = %s, want %s", got.State, model.RunCanceled)
		}
	})
}

// see SCENARIOS SP-31
func TestLoadEndedTaskSlots(t *testing.T) {
	parallel(t)
	t.Run("SP-31_a_live_run_of_an_ended_task_holds_its_slot", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.setHold(model.HoldStop, "")
		h.start()
		h.addTask(ownerTask("a1"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: RunID("a1", 1), TaskID: "a1", Number: 1, Slot: 1, Token: "t",
				State: model.RunWorking})
		})
		h.sql(`UPDATE tasks SET state = 'canceled' WHERE id = 'a1'`)
		var l load
		var err error
		h.onLoop(func(ctx context.Context) { l, err = h.s.load(ctx, h.alpha()) })
		if err != nil || !l.used[1] || l.busy != 0 {
			t.Errorf("load = used %v busy %d, err %v, want slot 1 used and no busy", l.used, l.busy, err)
		}
	})
	t.Run("SP-31_an_unreadable_runs_table_is_an_error_never_a_free_slot", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.setHold(model.HoldStop, "")
		h.start()
		h.addTask(ownerTask("a1"))
		h.sql(`UPDATE tasks SET state = 'canceled' WHERE id = 'a1'`)
		restore := h.renamed("runs")
		var err error
		h.onLoop(func(ctx context.Context) { _, err = h.s.load(ctx, h.alpha()) })
		restore()
		if err == nil {
			t.Error("load = nil, want an error for the unreadable runs")
		}
	})
}
