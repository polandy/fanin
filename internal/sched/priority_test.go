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
		if err := tx.SetRunState(ctx, run, model.RunSucceeded, "merged"); err != nil {
			return err
		}
		for _, to := range []model.TaskState{model.TaskPostMerge, model.TaskDone} {
			if err := tx.SetTaskState(ctx, id, to, "merged"); err != nil {
				return err
			}
		}
		return nil
	})
}

func TestDispatchPriority(t *testing.T) {
	parallel(t)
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
		h.pk.res = pick.Result{Task: pickedTodo}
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
		h.start()
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Fatalf("a2 runs = %d, want none before a1 is done", len(runs))
		}
		// a3 joins after the merge: while a1 gates, its slot is free for any ready task.
		h.merge("a1")
		h.clk.Advance(time.Minute)
		h.addTask(ownerTask("a3"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a3"); len(runs) != 0 {
			t.Errorf("a3 runs = %d, want none while the high a2 holds the slot", len(runs))
		}
	})
}

func prTask(id model.TaskID) model.Task {
	task := ownerTask(id)
	task.Branch, task.PR = "feat/old-"+string(id), 41
	return task
}

func TestDispatchOpenPRFirst(t *testing.T) {
	parallel(t)
	t.Run("CH-7_a_task_with_an_open_pr_starts_before_an_older_one_without", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(ownerTask("a1"))
		h.clk.Advance(time.Minute)
		h.addTask(prTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 runs = %d, want none while a2 finishes its open PR", len(runs))
		}
	})

	t.Run("CH-7_an_open_pr_ranks_above_the_owner_task", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.pk.res = pick.Result{Task: pickedTodo}
		h.addTask(ownerTask("a1"))
		h.clk.Advance(time.Minute)
		task := prTask("a2")
		task.OwnerTask = false
		h.addTask(task)
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 runs = %d, want none while a2 finishes its open PR", len(runs))
		}
	})

	t.Run("CH-7_a_high_task_still_starts_before_an_open_pr", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(prTask("a1"))
		h.clk.Advance(time.Minute)
		h.addTask(highTask(ownerTask("a2")))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 runs = %d, want none while the high a2 holds the slot", len(runs))
		}
	})

	t.Run("CH-7_a_ci_hold_still_blocks_an_open_pr_but_its_fix_task", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: mainRed, FixTask: "a2"})
			return err
		})
		h.addTask(prTask("a1"))
		h.clk.Advance(time.Minute)
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 runs = %d, want none while the ci hold blocks it", len(runs))
		}
	})
}

func TestDispatchMilestoneWork(t *testing.T) {
	parallel(t)
	t.Run("MS-4_milestone_work_starts_before_an_older_owner_task", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(ownerTask("a1"))
		h.clk.Advance(time.Minute)
		member := model.Task{ID: "a2", Title: titleLoop, Milestone: "alpha-m1"}
		h.addTask(member)
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 runs = %d, want none while the milestone task a2 holds the slot", len(runs))
		}
	})
	t.Run("MS-4_priority_still_ranks_above_milestone_work", func(t *testing.T) {
		h := newHarness(t, oneSlot())
		h.addTask(model.Task{ID: "a1", Title: titleLoop, Milestone: "alpha-m1"})
		h.clk.Advance(time.Minute)
		h.addTask(highTask(ownerTask("a2")))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 runs = %d, want none while the high a2 holds the slot", len(runs))
		}
	})
}
