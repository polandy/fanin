package sweep

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/worktree"
)

var start = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

type fakeReleaser struct {
	errs     map[string]error
	released []string
}

// testProject is the project name the sweep tests use.
const testProject = "alpha"

func (f *fakeReleaser) Release(_ context.Context, _ config.Project, path, _ string) error {
	if err := f.errs[path]; err != nil {
		return err
	}
	f.released = append(f.released, path)
	return nil
}

type env struct {
	st      *store.Store
	clk     *clock.Manual
	rel     *fakeReleaser
	runs    string
	trees   string
	project config.Project
	sw      Sweeper
}

func newEnv(t *testing.T) *env {
	t.Helper()
	clk := clock.NewManual(start)
	e := &env{st: storetest.Open(t, clk), clk: clk, rel: &fakeReleaser{errs: map[string]error{}},
		runs: t.TempDir(), trees: t.TempDir(), project: config.Project{Name: testProject, Path: "/srv/alpha"}}
	e.sw = Sweeper{Store: e.st, Worktrees: e.rel, Clock: clk, RunsDir: e.runs, Retain: RetainFor,
		WorktreeOf: func(_ config.Project, task model.Task, _ string) (string, bool) {
			return filepath.Join(e.trees, string(task.ID)), true
		}}
	return e
}

// finish stores task id with one run, ends it in state, and makes its worktree and run directory exist.
func (e *env) finish(t *testing.T, id model.TaskID, state model.TaskState) string {
	t.Helper()
	err := e.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: testProject, Title: "t", Shape: model.ShapePR,
			OwnerTask: true}); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: model.RunID(string(id) + "-r1"), TaskID: id, Number: 1,
			Branch: "feat/" + string(id), Token: "t"}); err != nil {
			return err
		}
		if state != model.TaskCanceled {
			if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
				return err
			}
		}
		return tx.SetTaskState(ctx, id, state, "")
	})
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(e.trees, string(id))
	for _, dir := range []string{tree, filepath.Join(e.runs, string(id)+"-r1")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return tree
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestSweep(t *testing.T) {
	const week = 7 * 24 * time.Hour
	t.Run("SW-1_a_clean_pushed_worktree_goes_a_week_after_done_or_canceled", func(t *testing.T) {
		e := newEnv(t)
		a := e.finish(t, "alpha-1", model.TaskDone)
		b := e.finish(t, "alpha-2", model.TaskCanceled)
		e.clk.Advance(week)
		if err := e.sw.Sweep(t.Context(), []config.Project{e.project}); err != nil {
			t.Fatal(err)
		}
		slices.Sort(e.rel.released)
		if diff := cmp.Diff([]string{a, b}, e.rel.released); diff != "" {
			t.Errorf("released (-want +got):\n%s", diff)
		}
	})
	t.Run("SW-2_a_young_or_live_task_keeps_its_worktree_and_logs", func(t *testing.T) {
		e := newEnv(t)
		e.finish(t, "alpha-1", model.TaskDone)
		e.clk.Advance(week)
		e.finish(t, "alpha-2", model.TaskFailed)
		e.finish(t, "alpha-3", model.TaskDone)
		e.clk.Advance(24 * time.Hour)
		if err := e.sw.Sweep(t.Context(), []config.Project{e.project}); err != nil {
			t.Fatal(err)
		}
		if want := []string{filepath.Join(e.trees, "alpha-1")}; !slices.Equal(e.rel.released, want) {
			t.Errorf("released = %v, want %v, the old done task", e.rel.released, want)
		}
		if !exists(filepath.Join(e.runs, "alpha-2-r1")) {
			t.Error("SW-2: the run directory of a failed task was removed")
		}
	})
	for _, cause := range []error{worktree.ErrDirty, worktree.ErrUnpushed} {
		t.Run("SW-3_a_"+cause.Error()+"_worktree_stays_and_the_rest_is_swept", func(t *testing.T) {
			e := newEnv(t)
			a := e.finish(t, "alpha-1", model.TaskDone)
			b := e.finish(t, "alpha-2", model.TaskDone)
			e.rel.errs[a] = cause
			e.clk.Advance(week)
			if err := e.sw.Sweep(t.Context(), []config.Project{e.project}); err != nil {
				t.Fatalf("a refused release is a warning, got %v", err)
			}
			if diff := cmp.Diff([]string{b}, e.rel.released); diff != "" {
				t.Errorf("released (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("SW-3_a_git_failure_is_returned_after_the_rest_was_tried", func(t *testing.T) {
		e := newEnv(t)
		a := e.finish(t, "alpha-1", model.TaskDone)
		e.finish(t, "alpha-2", model.TaskDone)
		e.rel.errs[a] = worktree.ErrGit
		e.clk.Advance(week)
		err := e.sw.Sweep(t.Context(), []config.Project{e.project})
		if !errors.Is(err, worktree.ErrGit) {
			t.Errorf("err = %v, want ErrGit", err)
		}
		if len(e.rel.released) != 1 {
			t.Errorf("released = %v, want the other tree", e.rel.released)
		}
	})
	t.Run("SW-4_run_directories_of_a_due_task_are_removed_even_when_the_worktree_stays", func(t *testing.T) {
		e := newEnv(t)
		a := e.finish(t, "alpha-1", model.TaskDone)
		e.rel.errs[a] = worktree.ErrDirty
		e.clk.Advance(week)
		if err := e.sw.Sweep(t.Context(), []config.Project{e.project}); err != nil {
			t.Fatal(err)
		}
		if exists(filepath.Join(e.runs, "alpha-1-r1")) {
			t.Error("SW-4: the run directory is still there")
		}
	})
}
