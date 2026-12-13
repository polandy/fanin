package sched

import (
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func TestTaskKeepsItsWorktreePath(t *testing.T) {
	t.Run("SP-12_a_worktree_dir_change_between_runs_leaves_the_saved_work_at_the_old_path", func(t *testing.T) {
		h, bw, _ := wallStopHarness(t, commitParse)
		bw.saved = wipHash
		h.start()
		run := h.startOwner("a1")
		old := h.startSpec(run.Worker.Agent).Worktree
		cfg := wallConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		cfg.Projects[0].WorktreeDir = t.TempDir()
		if err := h.reconfigure(cfg); err != nil {
			t.Fatal(err)
		}
		h.wallOut(run)
		h.stuckQuestion("a1")
		saves := bw.calls()
		if len(saves) != 1 || saves[0].tree != old {
			t.Fatalf("saves = %+v, want one at the old path %s", saves, old)
		}
	})

	t.Run("SP-12_a_task_without_a_worktree_lands_in_the_new_worktree_dir", func(t *testing.T) {
		h, _, _ := wallStopHarness(t, commitParse)
		h.start()
		h.startOwner("a1")
		dir := t.TempDir()
		cfg := wallConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		cfg.Projects[0].WorktreeDir = dir
		if err := h.reconfigure(cfg); err != nil {
			t.Fatal(err)
		}
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if got := filepath.Dir(h.startSpec(AgentName("a2", 1)).Worktree); got != dir {
			t.Errorf("a2 worktree dir = %s, want the new worktree_dir %s", got, dir)
		}
	})
}
