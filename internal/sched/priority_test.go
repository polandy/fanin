package sched

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/store"
)

// oneSlot is testConfig with one slot on alpha, so the dispatch order decides which task runs.
func oneSlot() config.Config {
	cfg := testConfig()
	cfg.Projects[0].MaxParallel = 1
	return cfg
}

func highTask(task model.Task) model.Task {
	task.Priority = model.PriorityHigh
	return task
}

// merge ends the working first run of id as merged.
func (h *harness) merge(id model.TaskID) {
	h.t.Helper()
	run := RunID(id, 1)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunResult(ctx, run, model.Result{Kind: model.ResultDonePR, PR: 7})
	})
	h.until(h.taskIn(id, model.TaskGating))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, to := range []model.TaskState{model.TaskPostMerge, model.TaskDone} {
			if err := tx.SetTaskState(ctx, id, to, "merged"); err != nil {
				return err
			}
		}
		return tx.SetRunState(ctx, run, model.RunSucceeded, "merged")
	})
}

func TestDispatchPriority(t *testing.T) {
	t.Run("CH-6_a_high_task_starts_before_an_older_normal_one", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(ownerTask("a1"))
		h.clk.Advance(time.Minute)
		h.addTask(highTask(ownerTask("a2")))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 runs = %d, want none while the high a2 holds the slot", len(runs))
		}
	})

	t.Run("CH-6_priority_ranks_above_the_owner_task", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.pk.res = pick.Result{Task: "next todo"}
		h.addTask(ownerTask("a1"))
		h.clk.Advance(time.Minute)
		h.addTask(highTask(model.Task{ID: "a2", Title: titleLoop}))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 runs = %d, want none while the high a2 holds the slot", len(runs))
		}
	})

	t.Run("CH-6_a_high_task_still_waits_for_its_after", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(ownerTask("a1"))
		h.clk.Advance(time.Minute)
		chained := highTask(ownerTask("a2"))
		chained.After = []model.TaskID{"a1"}
		h.addTask(chained)
		h.clk.Advance(time.Minute)
		h.addTask(ownerTask("a3"))
		h.start()
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Fatalf("a2 runs = %d, want none before a1 is done", len(runs))
		}
		h.merge("a1")
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a3"); len(runs) != 0 {
			t.Errorf("a3 runs = %d, want none while the high a2 holds the slot", len(runs))
		}
	})
}
