package sched

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/worktree"
)

const (
	keptLine  = "sched: reaper kept a resource"
	reviewOne = "/srv/review-one"
	reviewTwo = "/srv/review-two"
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
		go func() {
			_, _ = git.Run(t.Context(), runtime.Cmd{Argv: []string{gitBin, "-C", clone, fetchCmd}})
		}()
		<-fetching
		waiting := make(chan struct{}, 8)
		r.wt.setBefore(func(ctx context.Context, what string) {
			if what != tree {
				return
			}
			waiting <- struct{}{}
			_, _ = git.Run(ctx, runtime.Cmd{Argv: []string{gitBin, "-C", clone, "worktree", "list"}})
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
		r.until(func() bool { return len(r.leases()) == 1 })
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
		r.sqlOnLoop(`UPDATE tasks SET superseded_by = 'a1' WHERE id = 'a5'`)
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

// loopGates counts the For calls made on the loop and off it.
type loopGates struct {
	PRGates
	on, off atomic.Int64
}

func (g *loopGates) For(ctx context.Context, p config.Project, pr int) (gate.Reader, gate.Target, error) {
	if onLoopGoroutine() {
		g.on.Add(1)
	} else {
		g.off.Add(1)
	}
	return g.PRGates.For(ctx, p, pr)
}

// see SCENARIOS SW-25: resolving the gate of a PR runs git in the clone, so it may wait for the clone's lock.
func TestReconcileReadsHeadsOffTheLoop(t *testing.T) {
	r := prRig(t, mergeConfig(), greenPR())
	g := &loopGates{PRGates: r.gates}
	r.gates = g
	r.start()
	run := r.startPR("a1", "")
	r.onLoop(func(ctx context.Context) { r.s.readHead(ctx, r.alpha(), "a1", run, prNumber) })
	r.noBackground()
	if on, off := g.on.Load(), g.off.Load(); on != 0 || off == 0 {
		t.Errorf("Gates.For calls on the loop = %d, off it = %d; want none on it", on, off)
	}
}

// runnerFunc is a command runner of one function.
type runnerFunc func(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error)

func (f runnerFunc) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	return f(ctx, cmd)
}
