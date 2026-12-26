package sched

import (
	"context"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// parkedTasks is how many backlog tasks hold an open undriven episode in the many-episodes case.
const parkedTasks = 300

func backlogTask(id model.TaskID) model.Task {
	task := ownerTask(id)
	task.State = model.TaskBacklog
	return task
}

func TestBacklogIsNeverPicked(t *testing.T) {
	parallel(t)
	t.Run("CH-13_a_backlog_task_is_not_dispatched_while_a_later_queued_task_of_its_project_is", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(backlogTask("a1"))
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("backlog task a1 runs = %d, want none", len(runs))
		}
		if got := h.task("a1").State; got != model.TaskBacklog {
			t.Errorf("a1 state = %s, want %s", got, model.TaskBacklog)
		}
	})
	t.Run("CH-14_a_promoted_backlog_task_becomes_pickable", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(backlogTask("a1"))
		h.start()
		h.quiet()
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Fatalf("backlog task a1 runs = %d before the promote, want none", len(runs))
		}
		if err := owner.New(h.st, noDeliver{}, nil).Promote(h.t.Context(), "a1", ""); err != nil {
			t.Fatal(err)
		}
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})
}

// idleRun starts task id and reports its run with nothing that drives it on: the pass flags it undriven.
func (h *harness) idleRun(id model.TaskID) {
	h.t.Helper()
	run := h.startOwner(id)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, run.ID, model.RunReported, "")
	})
	h.quiet()
}

// undrivenBacklog adds backlog task id with an open undriven episode.
func (h *harness) undrivenBacklog(id model.TaskID) {
	h.t.Helper()
	h.addTask(backlogTask(id))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: projAlpha, TaskID: id,
			Detail: "no driver on 2 passes: backlog task, run none -", Attrs: model.Attrs{
				model.AttrRepair: string(model.RepairResume), model.AttrTaskState: string(model.TaskBacklog)}})
		return err
	})
}

// see SCENARIOS WD-30
func TestBacklogHasADriver(t *testing.T) {
	parallel(t)
	t.Run("WD-30_a_backlog_task_is_never_flagged_undriven_nor_counted", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(backlogTask("b1"))
		h.start()
		h.idleRun("a1")
		for range 2 * UndrivenPasses {
			h.advance(ReconcileEvery)
			h.quiet()
		}
		if got := h.events("a1", model.EventUndriven); len(got) != 1 {
			t.Fatalf("undriven events of the idle a1 = %q, want one", got)
		}
		if got := h.events("b1", model.EventUndriven); len(got) != 0 {
			t.Errorf("undriven events of backlog task b1 = %q, want none", got)
		}
		if n := h.stats.NoDriver(); n != 1 {
			t.Errorf("tasks without driver = %d, want only a1", n)
		}
	})
	t.Run("WD-30_a_task_that_left_the_backlog_is_flagged_undriven_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.undrivenBacklog("b1")
		h.start()
		h.quiet()
		if got := h.events("b1", model.EventDriven); len(got) != 1 {
			t.Fatalf("driven events of backlog task b1 = %q, want one", got)
		}
		if err := owner.New(h.st, noDeliver{}, nil).Promote(h.t.Context(), "b1", ""); err != nil {
			t.Fatal(err)
		}
		id := RunID("b1", 1)
		h.until(h.runIn(id, model.RunWorking))
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunState(ctx, id, model.RunReported, "") })
		h.quiet()
		for range 2 * UndrivenPasses {
			h.advance(ReconcileEvery)
			h.quiet()
		}
		got := h.eventsOf("b1", model.EventUndriven)
		if len(got) != 2 || got[1].Attrs[model.AttrTaskState] != string(model.TaskRunning) {
			t.Errorf("undriven events of b1 = %+v, want the old one and one of the running task", got)
		}
		if got := h.events("b1", model.EventDriven); len(got) != 1 {
			t.Errorf("driven events of b1 = %q, want no second one", got)
		}
		if n := h.stats.NoDriver(); n != 1 {
			t.Errorf("tasks without driver = %d, want b1", n)
		}
	})
	t.Run("WD-30_the_open_episodes_of_backlog_tasks_end_in_one_pass_with_one_driven_event_each", func(t *testing.T) {
		h := newHarness(t, testConfig())
		ids := make([]model.TaskID, parkedTasks)
		for i := range ids {
			ids[i] = model.TaskID(fmt.Sprintf("b%d", i+1))
			h.undrivenBacklog(ids[i])
		}
		ended := func(when string) {
			t.Helper()
			for _, id := range ids {
				got := h.eventsOf(id, model.EventDriven)
				if len(got) != 1 || got[0].Attrs[model.AttrDriver] != string(model.DriverBacklog) {
					t.Fatalf("%s: driven events of %s = %+v, want one naming the backlog", when, id, got)
				}
				if n := len(h.events(id, model.EventUndriven)); n != 1 {
					t.Errorf("%s: undriven events of %s = %d, want only the old one", when, id, n)
				}
				if got := h.task(id).State; got != model.TaskBacklog {
					t.Errorf("%s: %s = %s, want it still in the backlog", when, id, got)
				}
			}
		}
		h.start()
		h.quiet()
		ended("after the first pass")
		for range 2 * UndrivenPasses {
			h.advance(ReconcileEvery)
			h.quiet()
		}
		ended("after more passes")
		if n := h.stats.NoDriver(); n != 0 {
			t.Errorf("tasks without driver = %d, want 0", n)
		}
	})
}
