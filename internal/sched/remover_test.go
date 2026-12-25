package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/cleanup"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/worktree"
)

const (
	removerTree   = "/srv/alpha/.claude/worktrees/fanin-review-42"
	removerFixDir = "/srv/alpha-fix"
	removerBranch = "fix/x"
)

func removerProject() config.Project { return config.Project{Name: projAlpha, Path: "/srv/alpha"} }

func registerRes(t *testing.T, st interface {
	RegisterResource(context.Context, model.Resource) error
}, kind model.ResourceKind, locator string, task model.TaskID) {
	t.Helper()
	if err := st.RegisterResource(t.Context(), model.Resource{Kind: kind, Locator: locator, Project: projAlpha,
		TaskID: task, RunID: model.RunID(string(task) + "-1")}); err != nil {
		t.Fatal(err)
	}
}

func TestRemover(t *testing.T) {
	t.Run("SW-12_a_registered_review_worktree_is_removed_and_released", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(epoch))
		wt := &fakeWorktrees{}
		registerRes(t, st, model.ResourceReviewWorktree, removerTree, "a1")
		rm := Remover{Trees: wt, Store: st}
		if err := rm.Release(t.Context(), removerProject(), model.ResourceReviewWorktree, removerTree); err != nil {
			t.Fatalf("Release: %v", err)
		}
		if diff := cmp.Diff([]string{removerTree}, wt.removedAll()); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
		if open, _ := st.OpenResources(t.Context(), projAlpha); len(open) != 0 {
			t.Errorf("open = %v, want none", open)
		}
	})
	t.Run("SW-12_a_locator_nothing_registered_is_left_alone", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(epoch))
		wt := &fakeWorktrees{}
		rm := Remover{Trees: wt, Store: st}
		if err := rm.Release(t.Context(), removerProject(), model.ResourceReviewWorktree, removerTree); err != nil {
			t.Fatalf("Release: %v", err)
		}
		if got := wt.removedAll(); len(got) != 0 {
			t.Errorf("removed = %v, want none", got)
		}
	})
	t.Run("SW-12_a_failed_removal_is_an_error_and_the_row_stays_open", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(epoch))
		wt := &fakeWorktrees{}
		wt.setRemoveErr(errWorktree)
		registerRes(t, st, model.ResourceReviewWorktree, removerTree, "a1")
		rm := Remover{Trees: wt, Store: st}
		if err := rm.Release(t.Context(), removerProject(), model.ResourceReviewWorktree, removerTree); !errors.Is(err, errWorktree) {
			t.Fatalf("Release = %v, want %v", err, errWorktree)
		}
		if open, _ := st.OpenResources(t.Context(), projAlpha); len(open) != 1 {
			t.Errorf("open = %v, want the review worktree", open)
		}
	})
	t.Run("SW-12_a_kind_the_remover_cannot_remove_is_a_bad_locator", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(epoch))
		registerRes(t, st, model.ResourceRunDir, "/runs/a1-1", "a1")
		rm := Remover{Trees: &fakeWorktrees{}, Store: st}
		if err := rm.Release(t.Context(), removerProject(), model.ResourceRunDir, "/runs/a1-1"); !errors.Is(err, ErrBadLocator) {
			t.Errorf("Release = %v, want ErrBadLocator", err)
		}
	})
	t.Run("SW-13_a_task_releases_its_worktree_then_its_branch", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(epoch))
		wt := &fakeWorktrees{}
		registerRes(t, st, model.ResourceLocalBranch, BranchLocator("/srv/alpha", removerBranch), "a1")
		registerRes(t, st, model.ResourceWorktree, removerFixDir, "a1")
		registerRes(t, st, model.ResourceWorktree, "/srv/alpha-other", "b2")
		rm := Remover{Trees: wt, Store: st}
		if err := rm.ReleaseTask(t.Context(), removerProject(), "a1"); err != nil {
			t.Fatalf("ReleaseTask: %v", err)
		}
		if diff := cmp.Diff([]string{removerFixDir, removerBranch}, wt.removedAll()); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
		open, _ := st.OpenResources(t.Context(), projAlpha)
		if len(open) != 1 || open[0].TaskID != "b2" {
			t.Errorf("open = %v, want only the other task's worktree", open)
		}
	})
	t.Run("SW-13_a_dirty_worktree_stays_with_its_branch", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(epoch))
		wt := &fakeWorktrees{}
		wt.setDirty()
		registerRes(t, st, model.ResourceLocalBranch, BranchLocator("/srv/alpha", removerBranch), "a1")
		registerRes(t, st, model.ResourceWorktree, removerFixDir, "a1")
		rm := Remover{Trees: wt, Store: st}
		if err := rm.ReleaseTask(t.Context(), removerProject(), "a1"); !errors.Is(err, worktree.ErrDirty) {
			t.Fatalf("ReleaseTask = %v, want ErrDirty", err)
		}
		if got := wt.removedAll(); len(got) != 0 {
			t.Errorf("removed = %v, want none", got)
		}
		if open, _ := st.OpenResources(t.Context(), projAlpha); len(open) != 2 {
			t.Errorf("open = %v, want both rows", open)
		}
	})
}

// forgeFake answers the head branch of every PR and records the branches deleted on the forge.
type forgeFake struct{ deleted []string }

func (f *forgeFake) HeadBranch(context.Context, config.Project, int) (string, error) {
	return removerBranch, nil
}

func (f *forgeFake) DeleteBranch(_ context.Context, _ config.Project, b string) error {
	f.deleted = append(f.deleted, b)
	return nil
}

// withMergeCleanup wires the real cleanup.Cleaner onto the rig's store and worktrees and registers the task's
// worktree and branch.
func (r *mergeRig) withMergeCleanup() *forgeFake {
	r.t.Helper()
	rr := testutil.NewRecordingRunner(r.t)
	rr.Expect([]string{gitBin, "-C", r.alphaPath(), "remote", "prune", "origin"}, testutil.Reply{})
	f := &forgeFake{}
	r.cleaner = cleanup.New(rr, f, Remover{Trees: r.wt, Store: r.st})
	registerRes(r.t, r.st, model.ResourceWorktree, removerFixDir, "a1")
	registerRes(r.t, r.st, model.ResourceLocalBranch, BranchLocator(r.alphaPath(), removerBranch), "a1")
	return f
}

func (r *mergeRig) alphaPath() string { return alphaProject(r.t, r.cfg).Path }

func TestMergeReleasesThroughReaper(t *testing.T) {
	parallel(t)
	t.Run("SW-13_a_merge_removes_the_worktree_and_branch_through_the_reaper_path", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		f := r.withMergeCleanup()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		got := func() bool {
			rm := r.wt.removedAll()
			return slices.Contains(rm, removerFixDir) && slices.Contains(rm, removerBranch)
		}
		// The cleanup closes the resources after the removals, in the same background goroutine.
		r.untilOff(func() bool { return got() && r.s.background.Load() == 0 })
		if diff := cmp.Diff([]string{removerBranch}, f.deleted); diff != "" {
			t.Errorf("remote branches deleted (-want +got):\n%s", diff)
		}
		for _, o := range r.openRes() {
			if o.Kind == model.ResourceWorktree || o.Kind == model.ResourceLocalBranch {
				t.Errorf("%s %s is still open after the merge", o.Kind, o.Locator)
			}
		}
	})
	t.Run("SW-13_a_dirty_worktree_is_logged_and_the_merge_record_stands", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.withMergeCleanup()
		r.wt.setDirty()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		r.until(func() bool { return strings.Contains(r.logs.String(), CleanupFailed) })
		open, err := r.st.OpenResources(t.Context(), projAlpha)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(open, func(o model.Resource) bool { return o.Locator == removerFixDir }) {
			t.Errorf("open = %v, want %s kept", open, removerFixDir)
		}
	})
}

func TestReaperLeftoverAndTrigger(t *testing.T) {
	parallel(t)
	t.Run("SW-15_a_review_worktree_left_before_a_restart_goes_in_the_first_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.cancelled(run)
		registerRes(t, h.st, model.ResourceReviewWorktree, removerTree, "a1")
		h.restart()
		h.until(func() bool { return len(h.wt.removedAll()) > 0 })
		if got := h.wt.removedAll(); !strings.Contains(strings.Join(got, ","), removerTree) {
			t.Errorf("removed = %v, want the review worktree %s", got, removerTree)
		}
		if _, open := h.openRes()[model.ResourceReviewWorktree]; open {
			t.Error("the review worktree row is still open")
		}
	})
	t.Run("SW-16_a_trigger_runs_one_pass_without_the_clock", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.reap = NewReapTrigger()
		h.start()
		run := h.startOwner("a1")
		h.cancelled(run)
		if got := h.wt.removedAll(); len(got) != 0 {
			t.Fatalf("removed before the trigger = %v, want none", got)
		}
		h.reap.Request()
		h.until(func() bool { return len(h.wt.removedAll()) > 0 })
	})
	t.Run("SW-16_requests_before_the_read_are_one_signal", func(t *testing.T) {
		tr := NewReapTrigger()
		tr.Request()
		tr.Request()
		select {
		case <-tr.C():
		default:
			t.Fatal("no pending signal after two requests")
		}
		select {
		case <-tr.C():
			t.Error("a second signal is pending, want the requests merged into one")
		default:
		}
	})
	t.Run("SW-16_a_nil_trigger_never_fires", func(t *testing.T) {
		var tr *ReapTrigger
		tr.Request()
		select {
		case <-tr.C():
			t.Error("a nil trigger fired")
		default:
		}
	})
}
