package sched

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

const (
	keptLine  = "sched: reaper kept a resource"
	reviewOne = "/srv/review-one"
	reviewTwo = "/srv/review-two"
	reviewOld = "/srv/review-old"
	treeTwo   = "/srv/tree-two"
)

// heldRemoval holds every removal of one path until release closes or its ctx ends.
type heldRemoval struct {
	path        string
	in, release chan struct{}
	// cut is signalled when the ctx of a held removal ended first.
	cut chan struct{}
}

// holdRemoval makes the worktree fake hold the removal of path; the test's end releases it when the test did not.
func (h *harness) holdRemoval(path string) *heldRemoval {
	h.t.Helper()
	r := &heldRemoval{path: path, in: make(chan struct{}, 8), release: make(chan struct{}), cut: make(chan struct{}, 8)}
	end := released(h.t)
	h.wt.setBefore(func(ctx context.Context, what string) {
		if what != path {
			return
		}
		r.in <- struct{}{}
		select {
		case <-r.release:
		case <-end:
		case <-ctx.Done():
			r.cut <- struct{}{}
		}
	})
	return r
}

func (f *fakeWorktrees) setBefore(fn func(context.Context, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.before = fn
}

// gated waits until the gate judged task id.
func (h *harness) gated(id model.TaskID) {
	h.t.Helper()
	h.until(func() bool { _, ok := h.lastVerdict(id); return ok })
}

// reviewTree adds a failed task with an ended run that left the review worktree at path.
func (h *harness) reviewTree(id model.TaskID, path string) {
	h.t.Helper()
	h.addTask(model.Task{ID: id, State: model.TaskFailed})
	h.wipRun(id, model.RunFailed)
	h.registerFor(id, model.ResourceReviewWorktree, path)
}

func (h *harness) registerFor(id model.TaskID, kind model.ResourceKind, locator string) {
	h.t.Helper()
	if err := h.st.RegisterResource(h.t.Context(), model.Resource{Kind: kind, Locator: locator, Project: projAlpha,
		TaskID: id, RunID: RunID(id, 1)}); err != nil {
		h.t.Fatal(err)
	}
}

// openAt says whether the resource of kind at locator is open.
func (h *harness) openAt(kind model.ResourceKind, locator string) bool {
	h.t.Helper()
	rs, err := h.st.OpenResources(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, r := range rs {
		if r.Kind == kind && r.Locator == locator {
			return true
		}
	}
	return false
}

// minutesTried runs n reconcile passes and lists those in which tries grew, counted from 1.
func (h *harness) minutesTried(n int, tries func() int) []int {
	h.t.Helper()
	var out []int
	for m := 1; m <= n; m++ {
		before := tries()
		h.advance(ReconcileEvery)
		h.noBackground()
		if tries() > before {
			out = append(out, m)
		}
	}
	return out
}

// growing are the passes that try a failing removal: the pause doubles from ReconcileEvery up to one hour.
var growing = []int{1, 2, 4, 8, 16, 32, 64, 124}

// see SCENARIOS SW-25
func TestReaperNeverHoldsTheLoop(t *testing.T) {
	parallel(t)
	t.Run("SW-25_a_removal_that_hangs_lets_another_task_reach_its_gate", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR())
		r.start()
		ended := r.startOwner("a1")
		held := r.holdRemoval(r.wt.prepared()[0].Path)
		run := r.startPR("a2", "")
		r.cancelled(ended)
		r.advance(ReconcileEvery)
		r.await(held.in)
		r.report(run, donePR)
		r.gated("a2")
		if !r.openAt(model.ResourceWorktree, held.path) {
			t.Error("the worktree is released while its removal still runs")
		}
		close(held.release)
		r.until(func() bool { return !r.openAt(model.ResourceWorktree, held.path) })
	})

	t.Run("SW-25_a_sweep_that_waits_for_the_clone_lock_lets_another_task_reach_its_gate", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].WorktreeDir = t.TempDir()
		r := prRig(t, cfg, greenPR())
		tree := mkTree(t, cfg.Projects[0].WorktreeDir, "alpha-a5-left")
		r.addTask(model.Task{ID: "a5", State: model.TaskDone})
		clone := t.TempDir()
		fetching, fetched := make(chan struct{}, 1), released(t)
		git := runtime.SerialiseGit(runnerFunc(func(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
			if strings.Contains(strings.Join(cmd.Argv, " "), fetchCmd) {
				fetching <- struct{}{}
				select {
				case <-fetched:
				case <-ctx.Done():
				}
			}
			return runtime.Result{}, nil
		}), clock.NewManual(epoch))
		runGit := func(ctx context.Context, args ...string) {
			argv := append([]string{gitBin, "-C", clone}, args...)
			if _, err := git.Run(ctx, runtime.Cmd{Argv: argv}); err != nil && ctx.Err() == nil {
				t.Errorf("git %v: %v", args, err)
			}
		}
		go runGit(t.Context(), fetchCmd)
		<-fetching
		waiting := make(chan struct{}, 8)
		r.wt.setBefore(func(ctx context.Context, what string) {
			if what != tree {
				return
			}
			waiting <- struct{}{}
			runGit(ctx, "worktree", "list")
		})
		r.start()
		r.await(waiting)
		r.report(r.startPR("a2", ""), donePR)
		r.gated("a2")
		if n := r.wt.tries("remove " + tree); n != 0 {
			t.Errorf("removals of %s behind the held lock = %d, want none", tree, n)
		}
	})

	t.Run("SW-25_a_running_pass_is_not_started_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		held := h.holdRemoval(reviewOne)
		h.reviewTree("a1", reviewOne)
		h.reviewTree("a2", reviewTwo)
		h.start()
		h.await(held.in)
		for range 3 {
			h.advance(ReconcileEvery)
		}
		if n := len(held.in); n != 0 {
			t.Errorf("further removals of %s = %d while the first runs, want none", reviewOne, n)
		}
		if got := h.wt.removedAll(); len(got) != 0 {
			t.Errorf("removed %v while a removal runs, want one at a time", got)
		}
		close(held.release)
		h.noBackground()
		if diff := cmp.Diff([]string{reviewOne, reviewTwo}, h.wt.removedAll()); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS SW-26
func TestReaperChecksAgainBeforeItRemoves(t *testing.T) {
	parallel(t)
	t.Run("SW-26_a_task_that_starts_again_during_the_pass_keeps_its_resource", func(t *testing.T) {
		h := newHarness(t, testConfig())
		held := h.holdRemoval(reviewOne)
		h.reviewTree("a1", reviewOne)
		h.addTask(model.Task{ID: "a2", Title: "again", Prompt: "do a2", OwnerTask: true, State: model.TaskCanceled})
		h.wipRun("a2", model.RunCanceled)
		h.registerFor("a2", model.ResourceWorktree, treeTwo)
		h.start()
		h.await(held.in)
		h.sqlOnLoop(`UPDATE tasks SET state = 'queued' WHERE id = 'a2'`)
		close(held.release)
		h.until(func() bool { return !h.openAt(model.ResourceReviewWorktree, reviewOne) })
		h.noBackground()
		if diff := cmp.Diff([]string{reviewOne}, h.wt.removedAll()); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
		if !h.openAt(model.ResourceWorktree, treeTwo) {
			t.Error("the worktree of the task that started again is released")
		}
	})

	t.Run("SW-26_a_resource_released_during_the_pass_is_left_alone", func(t *testing.T) {
		h := newHarness(t, testConfig())
		held := h.holdRemoval(reviewOne)
		h.reviewTree("a1", reviewOne)
		h.reviewTree("a2", reviewTwo)
		h.start()
		h.await(held.in)
		if err := h.st.ReleaseResourceAt(t.Context(), model.ResourceReviewWorktree, reviewTwo); err != nil {
			t.Fatal(err)
		}
		close(held.release)
		h.noBackground()
		if diff := cmp.Diff([]string{reviewOne}, h.wt.removedAll()); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
	})

	t.Run("SW-26_a_task_that_starts_again_waits_for_the_removal_in_flight", func(t *testing.T) {
		h := newHarness(t, testConfig())
		held := h.holdRemoval(reviewOne)
		h.reviewTree("a1", reviewOne)
		h.start()
		h.await(held.in)
		h.setState("a1", model.TaskQueued)
		h.until(h.runIn(RunID("a1", 2), model.RunStarting))
		h.quiet()
		if got := h.wt.prepared(); len(got) != 0 {
			t.Errorf("prepared %v while the reaper removes for the task, want none", got)
		}
		close(held.release)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if h.openAt(model.ResourceReviewWorktree, reviewOne) {
			t.Error("the removed review worktree is still open")
		}
	})

	t.Run("SW-26_a_start_that_waits_for_a_removal_is_dropped_by_a_cancel", func(t *testing.T) {
		h := newHarness(t, testConfig())
		held := h.holdRemoval(reviewOne)
		h.reviewTree("a1", reviewOne)
		h.start()
		h.await(held.in)
		h.setState("a1", model.TaskQueued)
		h.until(h.runIn(RunID("a1", 2), model.RunStarting))
		h.cancelTask("a1")
		h.quiet()
		close(held.release)
		h.noBackground()
		if got := h.rt.starts(); len(got) != 0 {
			t.Errorf("starts = %v, want none for the canceled task", got)
		}
	})
}

// see SCENARIOS SW-26, SP-42
func TestSweepChecksAgainBeforeItRemoves(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name   string
		change func(h *harness, tree string)
	}{
		{"SW-26_a_directory_whose_task_starts_again_during_the_sweep_stays", func(h *harness, _ string) {
			h.sqlOnLoop(`UPDATE tasks SET state = 'paused' WHERE id = 'a6'`)
		}},
		{"SP-42_a_directory_whose_task_comes_to_owe_a_salvage_during_the_sweep_stays", func(h *harness, tree string) {
			h.owesSalvage("a6", tree)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, dir := sweepHarness(t)
			h.heldSalvage()
			first, second := mkTree(t, dir, "alpha-a5-one"), mkTree(t, dir, "alpha-a6-two")
			h.addTask(model.Task{ID: "a5", State: model.TaskDone})
			h.addTask(model.Task{ID: "a6", Title: "two", State: model.TaskCanceled})
			h.wipRun("a6", model.RunCanceled)
			held := h.holdRemoval(first)
			h.start()
			h.await(held.in)
			tc.change(h, second)
			close(held.release)
			h.onLoopUntil(func() bool { return !h.s.reaper.busy })
			if diff := cmp.Diff([]string{first}, h.wt.removedAll()); diff != "" {
				t.Errorf("removed (-want +got):\n%s", diff)
			}
		})
	}
}

// heldSalvage gives h, not started yet, a salvager whose pushes wait for the returned release or the end of the run.
func (h *harness) heldSalvage() (release func()) {
	h.t.Helper()
	bw := &fakeBranchWork{rt: h.rt, recorded: h.ended}
	h.branches = bw
	begin, release := bw.holdSalvage()
	begin()
	return release
}

// owesSalvage records the open worktree and the cancel of canceled task id, whose work is not saved yet.
func (h *harness) owesSalvage(id model.TaskID, tree string) {
	h.t.Helper()
	h.registerFor(id, model.ResourceWorktree, tree)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskCancelled, Project: projAlpha, TaskID: id})
		return err
	})
}

// see SCENARIOS SP-42
func TestReaperLeavesThePaneToTheSalvage(t *testing.T) {
	parallel(t)
	t.Run("SP-42_the_pane_of_a_task_that_owes_a_salvage_stays_until_the_salvage_ended", func(t *testing.T) {
		h := newHarness(t, testConfig())
		release := h.heldSalvage()
		for _, id := range []model.TaskID{"a1", "a2"} {
			h.addTask(model.Task{ID: id, Title: "left", State: model.TaskCanceled})
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateRun(ctx, model.Run{ID: RunID(id, 1), TaskID: id, Number: 1, State: model.RunCanceled,
					Token: "t", Worker: model.Worker{Agent: string(id), Pane: "pane-" + string(id)}})
			})
			h.registerFor(id, model.ResourcePane, string(id))
			if err := os.MkdirAll(h.files.RunDir(RunID(id, 1)), 0o750); err != nil {
				t.Fatal(err)
			}
		}
		h.owesSalvage("a1", treeTwo)
		h.start()
		h.until(func() bool { return !h.openAt(model.ResourcePane, "a2") })
		h.onLoopUntil(func() bool { return !h.s.reaper.busy })
		if diff := cmp.Diff([]string{"a2"}, h.rt.stops()); diff != "" {
			t.Errorf("stopped while a1 owes a salvage (-want +got):\n%s", diff)
		}
		if !h.openAt(model.ResourcePane, "a1") {
			t.Error("the pane of the task that owes a salvage is released")
		}
		release()
		h.noBackground()
		h.reapPass()
		if h.openAt(model.ResourcePane, "a1") {
			t.Error("the pane is still open after the salvage ended")
		}
	})
}

// see SCENARIOS SW-26
func TestStartWaitsForASharedWorktreeOrBranch(t *testing.T) {
	parallel(t)
	const user, title = model.TaskID("a5-2"), "shared"
	for _, tc := range []struct {
		name string
		// leave has the finished task a5 leave what the start of user needs and returns what the reaper removes.
		leave func(h *harness, tree worktree.Tree) string
	}{
		{"worktree", func(h *harness, tree worktree.Tree) string {
			h.registerFor("a5", model.ResourceWorktree, tree.Path)
			return tree.Path
		}},
		{"local_branch", func(h *harness, tree worktree.Tree) string {
			h.registerFor("a5", model.ResourceLocalBranch, BranchLocator(pathAlpha, tree.Branch))
			return tree.Branch
		}},
		{"directory_of_the_sweep", func(h *harness, tree worktree.Tree) string {
			return mkTree(h.t, filepath.Dir(tree.Path), filepath.Base(tree.Path))
		}},
	} {
		t.Run("SW-26_another_task_waits_for_the_removal_of_the_"+tc.name+"_it_uses", func(t *testing.T) {
			h, _ := sweepHarness(t)
			h.addTask(model.Task{ID: "a5", State: model.TaskDone})
			h.wipRun("a5", model.RunFailed)
			held := h.holdRemoval(tc.leave(h, worktree.For(alphaProject(t, h.cfg), string(user), false, title)))
			h.start()
			h.await(held.in)
			h.addTask(model.Task{ID: user, Title: title, Prompt: title, OwnerTask: true})
			h.until(h.runIn(RunID(user, 1), model.RunStarting))
			h.quiet()
			if got := h.wt.prepared(); len(got) != 0 {
				t.Errorf("prepared %v while the reaper removes it, want none", got)
			}
			close(held.release)
			h.until(h.runIn(RunID(user, 1), model.RunWorking))
		})
	}

	t.Run("SW-26_an_unreadable_run_fails_the_start_that_waited", func(t *testing.T) {
		h, q := queryFaulted(t, testConfig())
		held := h.holdRemoval(reviewOne)
		h.reviewTree("a1", reviewOne)
		h.start()
		h.await(held.in)
		h.setState("a1", model.TaskQueued)
		h.until(h.runIn(RunID("a1", 2), model.RunStarting))
		h.quiet()
		h.onLoop(func(ctx context.Context) {
			then := h.s.reaper.claim.then
			if len(then) != 1 {
				t.Errorf("starts that wait = %d, want 1", len(then))
				return
			}
			h.s.reaper.claim.then = nil
			q.set("FROM runs WHERE id", 0)
			then[0](ctx)
			q.set("", 0)
		})
		close(held.release)
		h.noBackground()
		if got := h.rt.starts(); len(got) != 0 {
			t.Errorf("starts = %v, want none for the unreadable run", got)
		}
		if !strings.Contains(h.logs.String(), "sched: spawn failed") {
			t.Error("the failed start is not logged")
		}
	})
}

// see SCENARIOS SW-26
func TestReaperAndReviewsShareTheWorktreePath(t *testing.T) {
	parallel(t)
	rig := func(t *testing.T) (*mergeRig, *stuckReviewer) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		stuck := &stuckReviewer{next: rv, in: make(chan struct{}, 1), release: released(t)}
		r.reviewer = stuck
		return r, stuck
	}
	t.Run("SW-26_a_review_waits_for_the_removal_of_a_review_worktree", func(t *testing.T) {
		r, stuck := rig(t)
		held := r.holdRemoval(reviewOne)
		r.reviewTree("a5", reviewOne)
		r.start()
		r.await(held.in)
		r.report(r.startPR("a1", ""), donePR)
		// The gate read holds a lease of its own first, so only the review's lease says the review began to wait.
		r.until(func() bool {
			return slices.ContainsFunc(r.leases(), func(l store.Lease) bool { return l.Kind == model.LeaseReview })
		})
		r.quiet()
		if n := len(stuck.in); n != 0 {
			t.Errorf("reviews during the removal = %d, want none", n)
		}
		close(held.release)
		r.await(stuck.in)
	})
	t.Run("SW-26_a_review_worktree_stays_while_the_replacement_is_reviewed", func(t *testing.T) {
		r, stuck := rig(t)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(stuck.in)
		r.reviewTree("a5", reviewOne)
		r.reviewTree("a4", reviewOld)
		r.sqlOnLoop(`UPDATE tasks SET superseded_by = 'a1' WHERE id = 'a5'`)
		r.sqlOnLoop(`UPDATE tasks SET superseded_by = 'a5' WHERE id = 'a4'`)
		r.reviewTree("a7", "/srv/review-of-a-cycle")
		r.sqlOnLoop(`UPDATE tasks SET superseded_by = 'a7' WHERE id = 'a7'`)
		r.reviewTree("a6", reviewTwo)
		r.reapPass()
		if diff := cmp.Diff([]string{reviewTwo}, r.wt.removedAll()); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS SW-27, SW-28
func TestReaperRetriesWithAGrowingPause(t *testing.T) {
	parallel(t)
	t.Run("SW-27_a_failing_resource_is_tried_with_a_growing_pause_and_logged_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		tree := h.wt.prepared()[0].Path
		h.wt.keepPath(tree, errWorktree)
		h.cancelled(run)
		got := h.minutesTried(130, func() int { return h.wt.tries("remove " + tree) })
		if diff := cmp.Diff(growing, got); diff != "" {
			t.Errorf("passes that tried (-want +got):\n%s", diff)
		}
		lines := func() int { return strings.Count(h.logs.String(), keptLine) }
		if n := lines(); n != 1 {
			t.Errorf("log lines of one unchanged failure = %d, want 1", n)
		}
		h.wt.keepPath(tree, fmt.Errorf("%w: %s", worktree.ErrUnpushed, tree))
		h.minutesTried(60, func() int { return h.wt.tries("remove " + tree) })
		if n := lines(); n != 2 {
			t.Errorf("log lines after the failure changed = %d, want 2", n)
		}
	})

	t.Run("SW-27_a_failing_directory_of_the_sweep_is_tried_with_a_growing_pause_and_logged_once", func(t *testing.T) {
		h, dir := sweepHarness(t)
		h.start()
		h.noBackground()
		tree := mkTree(t, dir, "alpha-a5-dirty")
		h.wt.keepPath(tree, fmt.Errorf("%w: has uncommitted files", worktree.ErrDirty))
		h.addTask(model.Task{ID: "a5", State: model.TaskDone})
		got := h.minutesTried(130, func() int { return h.wt.tries("remove " + tree) })
		if diff := cmp.Diff(growing, got); diff != "" {
			t.Errorf("passes that tried (-want +got):\n%s", diff)
		}
		if n := strings.Count(h.logs.String(), "sched: reaper kept a worktree directory"); n != 1 {
			t.Errorf("log lines of one unchanged failure = %d, want 1", n)
		}
	})

	t.Run("SW-27_a_resource_of_an_unknown_task_is_logged_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.registerFor("nobody", model.ResourceLocalBranch, BranchLocator(pathAlpha, "fix/x"))
		h.start()
		h.minutesTried(5, func() int { return 0 })
		if n := strings.Count(h.logs.String(), keptLine); n != 1 {
			t.Errorf("log lines = %d, want 1", n)
		}
	})

	t.Run("SW-28_a_requested_pass_tries_a_paused_resource_at_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.reap = NewReapTrigger()
		h.reviewTree("a1", reviewOne)
		h.wt.setRemoveErr(errWorktree)
		h.start()
		h.minutesTried(5, func() int { return 0 })
		h.wt.setRemoveErr(nil)
		h.reap.Request()
		h.until(func() bool { return !h.openAt(model.ResourceReviewWorktree, reviewOne) })
	})

	t.Run("SW-28_a_request_during_a_pass_runs_one_more_after_it", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.reap = NewReapTrigger()
		held := h.holdRemoval(reviewOne)
		h.reviewTree("a1", reviewOne)
		h.start()
		h.await(held.in)
		h.wt.setRemoveErr(errWorktree)
		h.reap.Request()
		h.until(func() bool { return len(h.reap.C()) == 0 })
		close(held.release)
		h.until(func() bool { return len(held.in) > 0 })
	})
}

// see SCENARIOS SW-29
func TestReaperEndsWithTheStop(t *testing.T) {
	parallel(t)
	stopped := func(t *testing.T) (*harness, *heldRemoval) {
		h := newHarness(t, testConfig())
		h.cfg.DrainTimeout = config.Duration(testDrainTimeout)
		h.drainSw = drain.New()
		held := h.holdRemoval(reviewOne)
		h.reviewTree("a1", reviewOne)
		h.reviewTree("a2", reviewTwo)
		h.start()
		h.await(held.in)
		h.unchecked.Store(true)
		h.drainSw.Stop()
		h.until(func() bool { return len(h.daemonEvents(model.EventDrainStarted)) == 1 })
		h.quiet()
		return h, held
	}
	t.Run("SW-29_a_stop_waits_for_the_removal_in_flight_and_starts_no_other", func(t *testing.T) {
		h, held := stopped(t)
		close(held.release)
		if err := h.loopEnded(); err != nil {
			t.Fatalf("Run after the drain = %v, want nil", err)
		}
		if diff := cmp.Diff([]string{reviewOne}, h.wt.removedAll()); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
		if h.openAt(model.ResourceReviewWorktree, reviewOne) || !h.openAt(model.ResourceReviewWorktree, reviewTwo) {
			t.Error("want the removed worktree released and the other one still open")
		}
	})
	t.Run("SW-29_the_drain_deadline_cuts_the_removal_in_flight", func(t *testing.T) {
		h, held := stopped(t)
		h.clk.Advance(testDrainTimeout + time.Second)
		<-held.cut
		if !h.openAt(model.ResourceReviewWorktree, reviewOne) {
			t.Error("the cut removal released its resource, want it open for the next start")
		}
	})
}

// runnerFunc is a command runner of one function.
type runnerFunc func(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error)

func (f runnerFunc) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	return f(ctx, cmd)
}
