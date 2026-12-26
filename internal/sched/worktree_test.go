package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

var errRefLock = fmt.Errorf("prepare: %w", &runtime.ExitError{Argv: []string{gitBin, fetchCmd}, Code: 1,
	StderrTail: "error: cannot lock ref 'refs/remotes/origin/main': is at a but expected b"})

var errWorktree = errors.New("fatal: no space left on device")

// fakeWorktrees records each prepared tree; err fails every prepare. A held branch fails its prepare with a
// HeldError until Release succeeds; releaseErr fails the release.
type fakeWorktrees struct {
	mu    sync.Mutex
	trees []worktree.Tree
	err   error
	// errs fail the next prepares one each, before err applies.
	errs       []error
	held       string
	releaseErr error
	released   []string
	// removeErr fails each Remove, RemoveDetached and DeleteBranch; removed lists what they removed.
	removeErr error
	removed   []string
	// dirty fails Remove with ErrDirty and DeleteBranch as git does on a branch still checked out.
	dirty bool
	// keep fails Remove of one path with its error.
	keep map[string]error
	// adoptErr fails Adoptable; the prepare of an adopted path succeeds as the fake has no git.
	adoptErr error
	// on lists what each call touched and the host of the project it was given.
	on []string
	// before, when set, runs at the start of each Remove, RemoveDetached and DeleteBranch with what it is about to remove.
	before func(ctx context.Context, what string)
}

// begin runs before for what. A caller on the loop has failed the test in offLoop; its ctx is ended, so that nothing
// holds the loop and hangs the test too.
func (f *fakeWorktrees) begin(ctx context.Context, what string) {
	f.mu.Lock()
	before := f.before
	f.mu.Unlock()
	if before == nil {
		return
	}
	if onLoopGoroutine() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		cancel()
	}
	before(ctx, what)
}

// tries counts the calls that touched what on this host.
func (f *fakeWorktrees) tries(what string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, o := range f.on {
		if o == what+" on "+config.HostLocal {
			n++
		}
	}
	return n
}

// at records what a call for p touched; f.mu is held.
func (f *fakeWorktrees) at(p config.Project, what string) {
	f.on = append(f.on, what+" on "+hostName(p))
}

// touched lists what the calls touched and on which host, each once.
func (f *fakeWorktrees) touched() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, o := range f.on {
		if !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	return out
}

func (f *fakeWorktrees) Adoptable(_ context.Context, _ config.Project, _ string) error {
	offLoop("Worktrees.Adoptable")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.adoptErr
}

var errCheckedOut = errors.New("error: cannot delete branch checked out at a worktree")

func (f *fakeWorktrees) Prepare(_ context.Context, p config.Project, t worktree.Tree) error {
	offLoop("Worktrees.Prepare")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.at(p, "prepare "+t.Path)
	f.trees = append(f.trees, t)
	if f.held != "" && t.Path != f.held {
		return &worktree.HeldError{Branch: t.Branch, Holder: f.held}
	}
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	return f.err
}

func (f *fakeWorktrees) Release(_ context.Context, _ config.Project, path, _ string) error {
	offLoop("Worktrees.Release")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, path)
	if f.releaseErr == nil {
		f.held = ""
	}
	return f.releaseErr
}

func (f *fakeWorktrees) reap(what string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeErr != nil {
		return f.removeErr
	}
	f.removed = append(f.removed, what)
	return nil
}

func (f *fakeWorktrees) Remove(ctx context.Context, p config.Project, path string) error {
	offLoop("Worktrees.Remove")
	f.begin(ctx, path)
	f.mu.Lock()
	f.at(p, "remove "+path)
	f.mu.Unlock()
	if f.isDirty() {
		return fmt.Errorf("%w: %s has uncommitted files", worktree.ErrDirty, path)
	}
	f.mu.Lock()
	err := f.keep[path]
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.reap(path)
}

func (f *fakeWorktrees) RemoveDetached(ctx context.Context, _ config.Project, path string) error {
	offLoop("Worktrees.RemoveDetached")
	f.begin(ctx, path)
	return f.reap(path)
}

func (f *fakeWorktrees) DeleteBranch(ctx context.Context, p config.Project, branch string) error {
	offLoop("Worktrees.DeleteBranch")
	f.begin(ctx, branch)
	f.mu.Lock()
	f.at(p, "delete "+branch)
	f.mu.Unlock()
	if f.isDirty() {
		return errCheckedOut
	}
	return f.reap(branch)
}

func (f *fakeWorktrees) isDirty() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dirty
}

func (f *fakeWorktrees) setDirty() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dirty = true
}

func (f *fakeWorktrees) keepPath(path string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keep == nil {
		f.keep = map[string]error{}
	}
	f.keep[path] = err
}

func (f *fakeWorktrees) removedAll() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}

func (f *fakeWorktrees) setRemoveErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeErr = err
}

func (f *fakeWorktrees) releasedTrees() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.released...)
}

func (f *fakeWorktrees) prepared() []worktree.Tree {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]worktree.Tree(nil), f.trees...)
}

func alphaProject(t *testing.T, cfg config.Config) config.Project {
	t.Helper()
	for _, p := range cfg.Projects {
		if p.Name == projAlpha {
			return p
		}
	}
	t.Fatalf("no project %s", projAlpha)
	return config.Project{}
}

func TestSpawnWorktree(t *testing.T) {
	parallel(t)
	t.Run("SP-12_the_worker_starts_in_its_own_prepared_worktree", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "alpha-7", Title: "gate", Prompt: "fix(gate): retry on a 502", OwnerTask: true})
		h.until(h.runIn(RunID("alpha-7", 1), model.RunWorking))
		want := worktree.For(alphaProject(t, h.cfg), "alpha-7", false, "fix(gate): retry on a 502")
		if diff := cmp.Diff([]worktree.Tree{want}, h.wt.prepared()); diff != "" {
			t.Errorf("prepared (-want +got):\n%s", diff)
		}
		spec := h.startSpec(AgentName("alpha-7", 1))
		if spec.Worktree != want.Path || spec.Worktree == pathAlpha {
			t.Errorf("spec worktree = %q, want %q", spec.Worktree, want.Path)
		}
		for _, s := range []string{want.Path, want.Branch} {
			if !strings.Contains(spec.Prompt, s) {
				t.Errorf("prompt lacks %q:\n%s", s, spec.Prompt)
			}
		}
	})

	t.Run("SP-12_two_slots_of_one_project_never_share_a_worktree", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "alpha-1", Title: "one", Prompt: "fix: same", OwnerTask: true})
		h.addTask(model.Task{ID: "alpha-2", Title: "two", Prompt: "fix: same", OwnerTask: true})
		h.until(h.runIn(RunID("alpha-1", 1), model.RunWorking))
		h.until(h.runIn(RunID("alpha-2", 1), model.RunWorking))
		a, b := h.startSpec(AgentName("alpha-1", 1)), h.startSpec(AgentName("alpha-2", 1))
		if a.Worktree == b.Worktree {
			t.Errorf("both slots start in %q", a.Worktree)
		}
		if trees := h.wt.prepared(); len(trees) != 2 || trees[0].Branch == trees[1].Branch {
			t.Errorf("prepared = %+v, want two trees on distinct branches", trees)
		}
	})

	t.Run("SP-12_a_failed_worktree_add_fails_the_spawn_before_any_start", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.err = errWorktree
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.run(RunID("a1", 1)); got.State != model.RunFailed {
			t.Errorf("run = %s, want failed", got.State)
		}
		if got := h.events("a1", model.EventTaskState); !strings.Contains(got[len(got)-1], errWorktree.Error()) {
			t.Errorf("task detail = %q, want the git error", got[len(got)-1])
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})

	t.Run("SP-28_a_git_lock_error_requeues_the_spawn_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.errs = []error{errRefLock}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.run(RunID("a1", 1)).State; got != model.RunFailed {
			t.Errorf("run 1 = %s, want failed", got)
		}
		if got := h.events("a1", model.EventTaskState); !slices.ContainsFunc(got, func(d string) bool {
			return strings.HasPrefix(d, LockRequeueDetail)
		}) {
			t.Errorf("task events = %q, want one with %q", got, LockRequeueDetail)
		}
		if got := h.task("a1").State; got == model.TaskFailed {
			t.Errorf("task = %s, want it running again", got)
		}
	})

	t.Run("SP-28_a_second_git_lock_error_fails_the_task", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.errs = []error{errRefLock, errRefLock}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.run(RunID("a1", 2)).State; got != model.RunFailed {
			t.Errorf("run 2 = %s, want failed", got)
		}
		if got := h.events("a1", model.EventTaskState); !strings.HasPrefix(got[len(got)-1], SpawnFailedDetail) {
			t.Errorf("task detail = %q, want a spawn failure", got[len(got)-1])
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})

	t.Run("SP-28_another_git_error_is_not_requeued", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.errs = []error{&runtime.ExitError{Code: 128, StderrTail: "fatal: not a git repository"}}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if n := len(h.runs("a1")); n != 1 {
			t.Errorf("runs = %d, want 1", n)
		}
	})

	t.Run("SP-12_an_opencode_worker_keeps_its_sandbox", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: "oc", Prompt: promptA1, OwnerTask: true, WorkerKind: kindOC})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.wt.prepared(); len(got) != 0 {
			t.Errorf("prepared = %+v, want none", got)
		}
		if spec := h.startSpec(AgentName("a1", 1)); spec.Worktree != pathAlpha {
			t.Errorf("spec worktree = %q, want the checkout %q", spec.Worktree, pathAlpha)
		}
	})

	t.Run("SP-12_a_follow_up_run_gets_the_same_worktree_and_its_handover_names_it", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, quietStall("hangs"))
		h.nudged(run.Worker.Agent, 1)
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.send(run.Worker.Agent, quietStall("still hangs"))
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		trees := h.wt.prepared()
		if len(trees) != 2 || trees[0] != trees[1] {
			t.Fatalf("prepared = %+v, want the same tree twice", trees)
		}
		got := h.startSpec(AgentName("a1", 2))
		if got.Worktree != trees[0].Path {
			t.Errorf("follow-up worktree = %q, want %q", got.Worktree, trees[0].Path)
		}
		if want := "### Worktree\n\n`" + trees[0].Path + "`"; !strings.Contains(got.Prompt, want) {
			t.Errorf("handover lacks %q:\n%s", want, got.Prompt)
		}
	})

	t.Run("SP-12_no_worktree_maker_fails_the_spawn_closed", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt = nil
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
}

func TestSpawnContinuedBranch(t *testing.T) {
	parallel(t)
	t.Run("SP-17_a_task_with_a_branch_adopts_it_instead_of_making_a_new_one", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "alpha-8", Title: "finish it", Prompt: "finish the old PR", OwnerTask: true,
			Branch: "feat/old-branch", PR: 41})
		h.until(h.runIn(RunID("alpha-8", 1), model.RunWorking))
		made := worktree.For(alphaProject(t, h.cfg), "alpha-8", false, "finish the old PR")
		want := worktree.Tree{Path: made.Path, Branch: "feat/old-branch", Adopt: true}
		if diff := cmp.Diff([]worktree.Tree{want}, h.wt.prepared()); diff != "" {
			t.Errorf("prepared (-want +got):\n%s", diff)
		}
		if spec := h.startSpec(AgentName("alpha-8", 1)); !strings.Contains(spec.Prompt, "feat/old-branch") {
			t.Errorf("prompt lacks the adopted branch:\n%s", spec.Prompt)
		}
	})
}

// seedEarlier stores task alpha-3 in state with one run on hint, before the loop starts.
func (h *harness) seedEarlier(state model.TaskState, hint string) string {
	h.t.Helper()
	h.addTask(model.Task{ID: earlierTask, Title: "earlier", Prompt: hint, OwnerTask: true})
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: RunID("alpha-3", 1), TaskID: "alpha-3", Number: 1, Hint: hint,
			Token: "t", Worker: model.Worker{Agent: AgentName("alpha-3", 1), Pane: "pane-alpha-3-1"}})
	})
	h.sql(fmt.Sprintf(`UPDATE tasks SET state = '%s' WHERE id = 'alpha-3'`, state))
	if state == model.TaskRunning {
		// A running task owns a live run; one with no live run is failed by the reconcile pass.
		h.sql(`UPDATE runs SET state = 'working' WHERE task_id = 'alpha-3'`)
	} else {
		h.sql(`UPDATE runs SET state = 'succeeded' WHERE task_id = 'alpha-3'`)
	}
	return worktree.For(alphaProject(h.t, h.cfg), "alpha-3", false, hint).Path
}

const (
	earlierBranch = "fix/3-earlier-work"
	earlierTask   = "alpha-3"
)

func TestSpawnHeldBranch(t *testing.T) {
	parallel(t)
	const hint = "fix: earlier work"
	continued := model.Task{ID: "alpha-8", Title: "finish it", Prompt: "finish the old PR", OwnerTask: true,
		Branch: earlierBranch, PR: 41}
	for _, state := range []model.TaskState{model.TaskDone, model.TaskCanceled, model.TaskFailed} {
		t.Run("SP-19_a_worktree_left_by_a_"+string(state)+"_task_is_released_and_the_spawn_goes_on", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.wt.held = h.seedEarlier(state, hint)
			h.start()
			h.addTask(continued)
			h.until(h.runIn(RunID("alpha-8", 1), model.RunWorking))
			if diff := cmp.Diff([]string{worktree.For(alphaProject(t, h.cfg), "alpha-3", false,
				hint).Path}, h.wt.releasedTrees()); diff != "" {
				t.Errorf("released (-want +got):\n%s", diff)
			}
			if n := len(h.wt.prepared()); n != 2 {
				t.Errorf("prepares = %d, want the failed one and the retry", n)
			}
		})
	}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"dirty", worktree.ErrDirty},
		{"unpushed", worktree.ErrUnpushed},
		{"unreadable", worktree.ErrGit},
	} {
		t.Run("SP-19_a_"+tc.name+"_worktree_of_a_done_task_fails_the_spawn_before_any_start", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.wt.held, h.wt.releaseErr = h.seedEarlier(model.TaskDone, hint), tc.err
			h.start()
			h.addTask(continued)
			h.until(h.taskIn("alpha-8", model.TaskFailed))
			if got := h.events("alpha-8", model.EventTaskState); !strings.Contains(got[len(got)-1], tc.err.Error()) {
				t.Errorf("task detail = %q, want %v", got[len(got)-1], tc.err)
			}
			if n := len(h.rt.starts()); n != 0 {
				t.Errorf("starts = %d, want none", n)
			}
		})
	}
	for _, state := range []model.TaskState{model.TaskPaused, model.TaskRunning} {
		t.Run("SP-37_a_worktree_of_a_"+string(state)+"_task_is_never_released_and_the_task_waits_queued", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.wt.held = h.seedEarlier(state, hint)
			h.start()
			h.addTask(continued)
			h.quiet()
			h.quiet()
			if got := h.wt.releasedTrees(); len(got) != 0 {
				t.Errorf("released = %v, want none", got)
			}
			if got := h.task("alpha-8").State; got != model.TaskQueued || len(h.wt.prepared()) != 0 {
				t.Errorf("alpha-8 %s with prepares %v, want it queued with none", got, h.wt.prepared())
			}
		})
	}
	t.Run("SP-19_unreadable_runs_of_the_holder_fail_the_spawn_without_a_release", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.held = h.seedEarlier(model.TaskDone, hint)
		h.sql(`UPDATE runs SET result = '{' WHERE task_id = 'alpha-3'`)
		h.start()
		h.addTask(continued)
		h.until(h.taskIn("alpha-8", model.TaskFailed))
		if got := h.events("alpha-8", model.EventTaskState); !strings.Contains(got[len(got)-1], "alpha-3") {
			t.Errorf("task detail = %q, want it to name the unreadable task alpha-3", got[len(got)-1])
		}
		if got := h.wt.releasedTrees(); len(got) != 0 {
			t.Errorf("released = %v, want none", got)
		}
	})
	t.Run("SP-35_a_clean_worktree_no_task_owns_is_adopted_and_the_run_starts_there", func(t *testing.T) {
		h := newHarness(t, testConfig())
		const byHand = "/srv/alpha-moved/alpha-8-finish-it"
		h.wt.held = byHand
		h.start()
		h.addTask(continued)
		h.until(h.runIn(RunID("alpha-8", 1), model.RunWorking))
		if got := h.wt.releasedTrees(); len(got) != 0 {
			t.Errorf("released = %v, want none", got)
		}
		if starts := h.rt.starts(); len(starts) != 1 || starts[0].Worktree != byHand {
			t.Errorf("starts = %+v, want one in %s", starts, byHand)
		}
		if got := h.openWorktrees("alpha-8"); got[len(got)-1] != byHand {
			t.Errorf("open worktrees = %v, want the adopted %s last", got, byHand)
		}
	})
	t.Run("SP-35_a_failed_prepare_of_the_adopted_worktree_fails_the_spawn", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.held, h.wt.errs = "/srv/alpha-by-hand", []error{errWorktree}
		h.start()
		h.addTask(continued)
		h.until(h.taskIn("alpha-8", model.TaskFailed))
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
	t.Run("SP-35_the_primary_checkout_is_never_adopted", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.held = alphaProject(t, h.cfg).Path
		h.start()
		h.addTask(continued)
		h.until(h.taskIn("alpha-8", model.TaskFailed))
		if got := h.events("alpha-8", model.EventTaskState); !strings.Contains(got[len(got)-1], "primary checkout") {
			t.Errorf("task detail = %q, want it to name the primary checkout", got[len(got)-1])
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
	t.Run("SP-35_a_dirty_worktree_no_task_owns_is_never_adopted", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.held, h.wt.adoptErr = "/srv/alpha-by-hand", worktree.ErrDirty
		h.start()
		h.addTask(continued)
		h.until(h.taskIn("alpha-8", model.TaskFailed))
		if got := h.events("alpha-8", model.EventTaskState); !strings.Contains(got[len(got)-1], "/srv/alpha-by-hand") {
			t.Errorf("task detail = %q, want it to name the worktree", got[len(got)-1])
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
	t.Run("SP-35_a_worktree_a_live_run_of_the_task_owns_is_never_adopted", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedEarlier(model.TaskRunning, hint)
		h.start()
		spec := runtime.RunSpec{TaskID: earlierTask, RunID: RunID("alpha-3", 2), Branch: earlierBranch,
			Worktree: "/srv/alpha-3-new"}
		held := &worktree.HeldError{Branch: spec.Branch, Holder: "/srv/alpha-moved/alpha-3"}
		var err error
		h.onLoop(func(ctx context.Context) { err = h.s.adoptHeld(ctx, h.alpha(), &spec, held) })
		if !errors.Is(err, worktree.ErrInUse) {
			t.Errorf("adoptHeld = %v, want ErrInUse", err)
		}
		if spec.Worktree != "/srv/alpha-3-new" {
			t.Errorf("worktree = %s, want it unchanged", spec.Worktree)
		}
	})
	t.Run("SP-35_an_unreadable_run_list_fails_the_adoption", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedEarlier(model.TaskDone, hint)
		h.sql(`UPDATE runs SET result = '{' WHERE task_id = 'alpha-3'`)
		h.start()
		spec := runtime.RunSpec{TaskID: earlierTask, RunID: RunID("alpha-3", 2), Branch: earlierBranch}
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.adoptHeld(ctx, h.alpha(), &spec, &worktree.HeldError{Branch: spec.Branch, Holder: "/srv/x"})
		})
		if err == nil || !strings.Contains(err.Error(), "alpha-3") {
			t.Errorf("adoptHeld = %v, want an error naming alpha-3", err)
		}
	})
}

// openWorktrees lists the open worktree locators of task, oldest first.
func (h *harness) openWorktrees(task model.TaskID) []string {
	h.t.Helper()
	rs, err := h.st.OpenResources(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, r := range rs {
		if r.Kind == model.ResourceWorktree && r.TaskID == task {
			out = append(out, r.Locator)
		}
	}
	return out
}
