package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// recommended is the label q recommends.
func recommended(t *testing.T, q model.OwnerQuestion) string {
	t.Helper()
	if q.Recommended < 0 || q.Recommended >= len(q.Options) {
		t.Fatalf("recommended = %d of %d options", q.Recommended, len(q.Options))
	}
	return q.Options[q.Recommended].Label
}

func TestNoStatusRecommendation(t *testing.T) {
	parallel(t)
	t.Run("AW-49_unsent_input_in_the_pane_recommends_resume", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.nudged(run.Worker.Agent, 1)
		h.send(run.Worker.Agent, unsentIdle())
		h.send(run.Worker.Agent, unsentIdle())
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := recommended(t, h.stuckQuestion("a1")); got != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", got, owner.StuckResume)
		}
	})

	t.Run("AW-49_a_task_with_an_open_pr_recommends_resume", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		task := ownerTask("a1")
		task.PR = prNumber
		h.addTask(task)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.silentStop(h.run(RunID("a1", 1)))
		if got := recommended(t, h.stuckQuestion("a1")); got != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", got, owner.StuckResume)
		}
	})

	t.Run("AW-49_unpushed_commits_recommend_resume", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.up.commits = []string{"9f8e7d keep this work"}
		h.start()
		run := h.startOwner("a1")
		agent := run.Worker.Agent
		h.send(agent, idle())
		h.nudged(agent, 1)
		h.send(agent, idle())
		h.nudged(agent, 2)
		h.send(agent, idle())
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := recommended(t, h.stuckQuestion("a1")); got != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", got, owner.StuckResume)
		}
	})

	t.Run("AW-49_nothing_to_keep_recommends_cancel", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		h.silentStop(h.startOwner("a1"))
		if got := recommended(t, h.stuckQuestion("a1")); got != owner.StuckCancel {
			t.Errorf("recommended = %q, want %q", got, owner.StuckCancel)
		}
	})
}
