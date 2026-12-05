package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

func backlogTask(id model.TaskID) model.Task {
	task := ownerTask(id)
	task.State = model.TaskBacklog
	return task
}

func TestBacklogIsNeverPicked(t *testing.T) {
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
