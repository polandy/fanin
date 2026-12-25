package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

func TestSupersededWait(t *testing.T) {
	parallel(t)
	t.Run("OA-22_a_cancel_with_a_replacement_points_the_dependent_at_it_and_asks_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		h.startOwner("a1")
		next := ownerTask("a2")
		next.After = []model.TaskID{"a1"}
		h.addTask(next)
		h.addTask(ownerTask("a3"))
		if err := svc.Cancel(t.Context(), "a1", "a3", "redo"); err != nil {
			t.Fatal(err)
		}
		got, err := h.st.Task(t.Context(), "a2")
		if err != nil || len(got.After) != 1 || got.After[0] != "a3" {
			t.Fatalf("a2 = %+v, %v; want it to wait on a3", got, err)
		}
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		h.report(h.run(RunID("a3", 1)), model.Result{Kind: model.ResultNothing, Text: textNoTodo})
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if n := h.questionsOf("a2"); n != 0 {
			t.Errorf("open questions of a2 = %d, want none", n)
		}
	})

	t.Run("CH-17_on_start_a_wait_whose_chain_ends_open_asks_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.addTask(model.Task{ID: "a1", Title: "replaced"})
		h.addTask(model.Task{ID: "a2", Title: dependentTitle, After: []model.TaskID{"a1"}})
		h.addTask(model.Task{ID: "a3", Title: "redo", After: []model.TaskID{"a4"}})
		h.addTask(model.Task{ID: "a4", Title: "spawn gone"})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskCanceled, "obsolete"); err != nil {
				return err
			}
			if err := tx.SetTaskSupersededBy(ctx, "a1", "a3"); err != nil {
				return err
			}
			for _, s := range []model.TaskState{model.TaskRunning, model.TaskFailed} {
				if err := tx.SetTaskState(ctx, "a4", s, "spawn failed"); err != nil {
					return err
				}
			}
			return nil
		})
		h.start()
		h.checkStuck(h.stuckQuestion("a3"), []string{owner.StuckRelease, owner.StuckCancel}, "a3 waits on failed a4")
		h.quiet()
		if n := h.questionsOf("a2"); n != 0 {
			t.Errorf("open questions of a2 = %d, want none behind the queued a3", n)
		}
		h.restart()
		if n := h.questionsOf("a2"); n != 0 {
			t.Errorf("open questions of a2 after a restart = %d, want none", n)
		}
	})
}
