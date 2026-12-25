package sched

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// openRes lists the open resources of project alpha by kind and locator.
func (h *harness) openRes() map[model.ResourceKind]model.Resource {
	h.t.Helper()
	rs, err := h.st.OpenResources(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[model.ResourceKind]model.Resource{}
	for _, r := range rs {
		out[r.Kind] = r
	}
	return out
}

func (h *harness) scans() int {
	h.t.Helper()
	var n int
	h.onLoop(func(context.Context) { n = h.s.reapScans })
	return n
}

// reapPass moves the clock to the next reconcile pass and waits until its reaper looked at a resource.
func (h *harness) reapPass() {
	h.t.Helper()
	h.reapAfter(ReconcileEvery)
}

// reapAfter moves the clock by d and waits until a reaper pass that looked at a resource ended.
func (h *harness) reapAfter(d time.Duration) {
	h.t.Helper()
	h.onLoopUntil(func() bool { return !h.s.reaper.busy })
	before := h.scans()
	h.advance(d)
	h.onLoopUntil(func() bool { return h.s.reapScans > before && !h.s.reaper.busy })
}

// faultKind makes each registration of kind abort.
func (h *harness) faultKind(kind model.ResourceKind) {
	h.t.Helper()
	h.sql(fmt.Sprintf(`CREATE TRIGGER fault_kind BEFORE INSERT ON resources WHEN NEW.kind = '%s'
		BEGIN SELECT RAISE(ABORT, 'injected fault'); END`, kind))
}

// cancelled cancels a running task and waits until the cancel closed its pane.
func (h *harness) cancelled(run model.Run) {
	h.t.Helper()
	h.cancelTask(run.TaskID)
	h.until(h.taskIn(run.TaskID, model.TaskCanceled))
	h.until(h.stopped(run.Worker.Agent))
}

func (f *fakeRuntime) setStopErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopErr = err
}

func kindsOf(rs map[model.ResourceKind]model.Resource) []model.ResourceKind {
	var out []model.ResourceKind
	for k := range rs {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// see SCENARIOS SW-1, SW-2, SW-3, SW-4: the reaper does what the hourly sweep did.
func TestReaper(t *testing.T) {
	parallel(t)
	all := []model.ResourceKind{model.ResourceLocalBranch, model.ResourcePane, model.ResourceRunDir,
		model.ResourceWorktree}

	t.Run("SW-6_an_orphan_worktree_of_a_canceled_task_is_removed_in_one_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		open := h.openRes()
		if diff := cmp.Diff(all, kindsOf(open)); diff != "" {
			t.Fatalf("registered kinds (-want +got):\n%s", diff)
		}
		tree := h.wt.prepared()[0]
		h.cancelled(run)
		h.reapPass()
		if diff := cmp.Diff([]string{tree.Path, tree.Branch}, h.wt.removedAll()); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]model.ResourceKind{model.ResourceRunDir}, kindsOf(h.openRes())); diff != "" {
			t.Errorf("open after the pass (-want +got):\n%s", diff)
		}
		dir := open[model.ResourceRunDir].Locator
		h.reapAfter(RunDirRetain)
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("run dir %s after its retention: %v, want gone", dir, err)
		}
		if got := h.openRes(); len(got) != 0 {
			t.Errorf("open after the retention = %v, want none", kindsOf(got))
		}
	})

	t.Run("SW-7_the_resources_of_a_running_task_are_left_alone", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.reapPass()
		if n := h.scans(); n == 0 {
			t.Fatal("reaper scanned nothing")
		}
		if diff := cmp.Diff(all, kindsOf(h.openRes())); diff != "" {
			t.Errorf("open (-want +got):\n%s", diff)
		}
		if got := h.wt.removedAll(); len(got) != 0 {
			t.Errorf("removed = %v, want none", got)
		}
		if got := h.rt.stops(); len(got) != 0 {
			t.Errorf("stops = %v, want none", got)
		}
		if _, err := os.Stat(h.files.RunDir(run.ID)); err != nil {
			t.Errorf("run dir: %v, want it kept", err)
		}
	})

	t.Run("SW-8_a_failed_removal_keeps_the_row_with_its_error_and_is_retried", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.wt.setRemoveErr(errWorktree)
		h.cancelled(run)
		h.reapPass()
		open := h.openRes()
		for _, k := range []model.ResourceKind{model.ResourceWorktree, model.ResourceLocalBranch} {
			if got := open[k].LastError; !strings.Contains(got, errWorktree.Error()) {
				t.Errorf("%s last error = %q, want %q", k, got, errWorktree)
			}
		}
		h.wt.setRemoveErr(nil)
		h.reapPass()
		if diff := cmp.Diff([]model.ResourceKind{model.ResourceRunDir}, kindsOf(h.openRes())); diff != "" {
			t.Errorf("open after the retry (-want +got):\n%s", diff)
		}
	})

	t.Run("SW-8_failed_removals_do_not_starve_a_later_due_resource", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		for i := range ReapPerPass + 1 {
			r := model.Resource{Kind: model.ResourceWorktree, Locator: fmt.Sprintf("/srv/stuck-%d", i),
				Project: projAlpha, TaskID: run.TaskID, RunID: run.ID}
			if err := h.st.RegisterResource(t.Context(), r); err != nil {
				t.Fatal(err)
			}
		}
		h.wt.setRemoveErr(errWorktree)
		h.cancelled(run)
		h.reapAfter(RunDirRetain)
		h.reapPass()
		open, err := h.st.OpenResources(t.Context(), projAlpha)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range open {
			if r.Kind == model.ResourceRunDir {
				t.Errorf("run dir %s still open behind %d failing worktrees", r.Locator, ReapPerPass+1)
			}
			if r.LastError == "" {
				t.Errorf("%s %s never tried", r.Kind, r.Locator)
			}
		}
	})

	t.Run("SW-9_a_dirty_worktree_is_kept_and_reported_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.wt.setDirty()
		h.cancelled(run)
		h.reapPass()
		h.reapPass()
		if got := h.openRes()[model.ResourceWorktree].LastError; got != model.ResourceDirty {
			t.Errorf("worktree last error = %q, want %q", got, model.ResourceDirty)
		}
		kept := h.events("a1", model.EventResourceKept)
		if len(kept) != 1 || !strings.Contains(kept[0], h.wt.prepared()[0].Path) {
			t.Errorf("resource_kept events = %q, want one naming the worktree", kept)
		}
	})

	for _, kind := range all {
		t.Run("SW-10_a_failed_"+string(kind)+"_registration_prevents_the_creation", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.faultKind(kind)
			h.start()
			h.addTask(ownerTask("a1"))
			h.until(h.taskIn("a1", model.TaskFailed))
			if got := h.rt.starts(); len(got) != 0 {
				t.Errorf("starts = %d, want none", len(got))
			}
			if got := h.wt.prepared(); len(got) != 0 {
				t.Errorf("prepared = %v, want none", got)
			}
			if _, err := os.Stat(h.files.RunDir(RunID("a1", 1))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("run dir: %v, want none", err)
			}
			if d := h.lastDetail("a1"); !strings.Contains(d, string(kind)) {
				t.Errorf("task detail = %q, want it to name %s", d, kind)
			}
		})
	}

	t.Run("SW-11_an_analysis_pane_left_open_by_a_failed_stop_is_closed_by_the_reaper", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.stopErr = errPaneGone
		h.start()
		run := h.startAnalysis("a1")
		h.report(run, model.Result{Kind: model.ResultNothing, Text: textNoTodo})
		h.until(h.logged(closeByHnd))
		if _, ok := h.openRes()[model.ResourcePane]; !ok {
			t.Fatal("pane resource released before the reaper closed it")
		}
		h.rt.setStopErr(nil)
		h.reapPass()
		if n := len(h.rt.stops()); n != 2 {
			t.Errorf("stops = %d, want the failed close and the reaper's", n)
		}
		if _, ok := h.openRes()[model.ResourcePane]; ok {
			t.Error("pane resource still open after the reaper closed it")
		}
	})
}
