package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestOneLiveRunPerTask(t *testing.T) {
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
