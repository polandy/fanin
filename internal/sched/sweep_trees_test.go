package sched

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/worktree"
)

// sweepHarness runs alpha with a worktree_dir holding one directory per name.
func sweepHarness(t *testing.T, names ...string) (*harness, string) {
	t.Helper()
	cfg := testConfig()
	dir := t.TempDir()
	cfg.Projects[0].WorktreeDir = dir
	for _, n := range names {
		if err := os.Mkdir(filepath.Join(dir, n), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	return newHarness(t, cfg), dir
}

func TestSweepWorktreeDir(t *testing.T) {
	parallel(t)
	t.Run("SW-18_a_dirty_or_unpushed_directory_stays_and_is_reported", func(t *testing.T) {
		h, dir := sweepHarness(t, "alpha-a5-dirty", "alpha-a6-unpushed")
		h.addTask(model.Task{ID: "a5", State: model.TaskDone})
		h.addTask(model.Task{ID: "a6", State: model.TaskCanceled})
		h.wt.keepPath(filepath.Join(dir, "alpha-a5-dirty"), fmt.Errorf("%w: has uncommitted files", worktree.ErrDirty))
		h.wt.keepPath(filepath.Join(dir, "alpha-a6-unpushed"), fmt.Errorf("%w: commits", worktree.ErrUnpushed))
		h.start()
		h.reapPass()
		h.reapPass()
		if got := h.wt.removedAll(); len(got) != 0 {
			t.Errorf("removed = %v, want none", got)
		}
		for id, name := range map[model.TaskID]string{"a5": "alpha-a5-dirty", "a6": "alpha-a6-unpushed"} {
			kept := h.events(id, model.EventResourceKept)
			if len(kept) != 1 || !strings.Contains(kept[0], filepath.Join(dir, name)) {
				t.Errorf("%s resource_kept events = %q, want one naming %s", id, kept, name)
			}
		}
	})

	t.Run("SW-18_an_undeletable_directory_is_reported", func(t *testing.T) {
		h, dir := sweepHarness(t, "alpha-a5-root")
		h.addTask(model.Task{ID: "a5", State: model.TaskDone})
		h.wt.keepPath(filepath.Join(dir, "alpha-a5-root"), fmt.Errorf("%w: delete failed", worktree.ErrLeftover))
		h.start()
		h.reapPass()
		if kept := h.events("a5", model.EventResourceKept); len(kept) != 1 {
			t.Errorf("resource_kept events = %q, want one", kept)
		}
	})

	t.Run("SW-18_the_sweep_removes_a_finished_directory_and_keeps_the_rest", func(t *testing.T) {
		h, dir := sweepHarness(t, "alpha-a5-done", "alpha-a6-open", "alpha-a7-failed", "alpha-a9-nobody", "beta-a1-x",
			"alpha")
		h.addTask(model.Task{ID: "a5", State: model.TaskDone})
		h.addTask(model.Task{ID: "a6", State: model.TaskRunning})
		h.addTask(model.Task{ID: "a7", State: model.TaskFailed})
		if err := os.WriteFile(filepath.Join(dir, "alpha-notes.txt"), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.start()
		h.reapPass()
		got := h.wt.removedAll()
		slices.Sort(got)
		got = slices.Compact(got)
		want := []string{filepath.Join(dir, "alpha-a5-done")}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
	})

	t.Run("SW-18_a_clean_pushed_directory_no_task_owns_stays_and_is_reported_once", func(t *testing.T) {
		h, dir := sweepHarness(t, "alpha-foreign")
		h.start()
		h.reapPass()
		h.reapPass()
		if got := h.wt.removedAll(); len(got) != 0 {
			t.Errorf("removed = %v, want none", got)
		}
		if _, err := os.Stat(filepath.Join(dir, "alpha-foreign")); err != nil {
			t.Errorf("directory of no task: %v, want it kept", err)
		}
		kept := h.events("", model.EventResourceKept)
		if len(kept) != 1 || !strings.Contains(kept[0], "skipped: not owned") ||
			!strings.Contains(kept[0], filepath.Join(dir, "alpha-foreign")) {
			t.Errorf("resource_kept events = %q, want one 'skipped: not owned' naming the directory", kept)
		}
	})

	t.Run("SW-18_a_project_without_worktree_dir_is_not_swept", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(model.Task{ID: "a5", State: model.TaskDone})
		h.start()
		h.startOwner("a1")
		h.reapPass()
		if got := h.wt.removedAll(); len(got) != 0 {
			t.Errorf("removed = %v, want none", got)
		}
	})

	t.Run("SW-18_a_remote_project_is_not_swept_here", func(t *testing.T) {
		h, dir := sweepHarness(t, "alpha-a5-done")
		h.addTask(model.Task{ID: "a5", State: model.TaskDone})
		s := &Scheduler{d: Deps{Worktrees: h.wt, Store: h.st, Log: slog.New(slog.DiscardHandler)}}
		p := h.cfg.Projects[0]
		p.Host = hostFar
		s.projects = []config.Project{p}
		s.sweepTrees(t.Context())
		if got := h.wt.removedAll(); len(got) != 0 {
			t.Errorf("removed = %v from %s, want none", got, dir)
		}
	})
}

// mkTree makes the directory name in dir and returns its path.
func mkTree(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.Mkdir(path, 0o750); err != nil {
		t.Fatal(err)
	}
	return path
}
