package sched

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/worktree"
)

const (
	goneBranch = WipBranchPrefix + "a0"
	goneTask   = "a1"
	goneHint   = "fix: finish the replaced work"
	// goneDetail leads the event that names the missing branch.
	goneDetail = "branch missing on origin: "
)

var errGone = fmt.Errorf("prepare: %w: project alpha: origin has no branch %s", worktree.ErrBranchMissing, goneBranch)

// lsRemoteFailed is the ls-remote for the continued branch that ended with stderr instead of an answer.
func lsRemoteFailed(stderr string) error {
	return fmt.Errorf("%w: %w", worktree.ErrGit, &runtime.ExitError{Code: 128, StderrTail: stderr,
		Argv: []string{gitBin, "-C", pathAlpha, "ls-remote", "--exit-code", rhOrigin, "refs/heads/" + goneBranch}})
}

// continuing is a task that continues goneBranch, with its open PR when pr is set.
func continuing(pr int) model.Task {
	return model.Task{ID: goneTask, Title: "finish the work", Prompt: goneHint, OwnerTask: true, Branch: goneBranch, PR: pr}
}

// localBranches lists the open local branch resources of alpha.
func (h *harness) localBranches() []string {
	h.t.Helper()
	rs, err := h.st.OpenResources(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, r := range rs {
		if r.Kind == model.ResourceLocalBranch {
			out = append(out, r.Locator)
		}
	}
	return out
}

// freshRecorded counts the task_state events that name goneBranch as missing.
func (h *harness) freshRecorded() int {
	h.t.Helper()
	n := 0
	for _, d := range h.events(goneTask, model.EventTaskState) {
		if strings.HasPrefix(d, goneDetail) && strings.Contains(d, goneBranch) {
			n++
		}
	}
	return n
}

// see SCENARIOS SP-41
func TestSpawnMissingBranch(t *testing.T) {
	parallel(t)
	t.Run("SP-41_without_a_pr_the_task_starts_on_a_fresh_branch_and_records_the_missing_one", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.wt.errs = []error{errGone}
		h.start()
		h.addTask(continuing(0))
		h.addTask(model.Task{ID: "d1", Title: "waits", Prompt: "fix: later", OwnerTask: true, After: []model.TaskID{goneTask}})
		h.until(h.runIn(RunID(goneTask, 2), model.RunWorking))
		fresh := worktree.For(alphaProject(t, h.cfg), goneTask, false, goneHint)
		adopted := worktree.Tree{Path: fresh.Path, Branch: goneBranch, Adopt: true}
		if diff := cmp.Diff([]worktree.Tree{adopted, fresh}, h.wt.prepared()); diff != "" {
			t.Errorf("prepared (-want +got):\n%s", diff)
		}
		if got := h.task(goneTask).Branch; got != "" {
			t.Errorf("task branch = %q, want it cleared", got)
		}
		if n := h.freshRecorded(); n != 1 {
			t.Errorf("events naming %s = %d, want 1: %q", goneBranch, n, h.events(goneTask, model.EventTaskState))
		}
		h.quiet()
		if n := h.questionsOf(goneTask) + h.questionsOf("d1"); n != 0 {
			t.Errorf("open questions = %d, want none for the task and its dependent", n)
		}
		if got := h.task("d1").State; got != model.TaskQueued {
			t.Errorf("dependent = %s, want it still queued", got)
		}
	})

	t.Run("SP-41_the_fresh_prompt_is_that_of_a_task_that_never_had_a_branch", func(t *testing.T) {
		promptOf := func(branch string, errs ...error) string {
			h := newHarness(t, testConfig())
			h.wt.errs = errs
			h.start()
			task := continuing(0)
			task.Branch = branch
			h.addTask(task)
			h.until(h.runIn(RunID(goneTask, len(errs)+1), model.RunWorking))
			return h.startSpec(AgentName(goneTask, len(errs)+1)).Prompt
		}
		want := promptOf("")
		for name, errs := range map[string][]error{"at_once": {errGone}, "after_a_locked_start": {errGone, errRefLock}} {
			if diff := cmp.Diff(want, promptOf(goneBranch, errs...)); diff != "" {
				t.Errorf("%s: prompt differs from a fresh task's (-want +got):\n%s", name, diff)
			}
		}
	})

	t.Run("SP-41_a_local_branch_of_that_name_is_no_longer_the_reapers", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.wt.errs = []error{errGone}
		h.start()
		h.addTask(continuing(0))
		h.until(h.runIn(RunID(goneTask, 2), model.RunWorking))
		fresh := worktree.For(alphaProject(t, h.cfg), goneTask, false, goneHint)
		if diff := cmp.Diff([]string{BranchLocator(pathAlpha, fresh.Branch)}, h.localBranches()); diff != "" {
			t.Errorf("open local branches (-want +got):\n%s", diff)
		}
		if got := append(h.wt.removedAll(), h.wt.releasedTrees()...); len(got) != 0 {
			t.Errorf("removed = %q, want nothing", got)
		}
	})

	t.Run("SP-41_with_an_open_pr_the_spawn_fails_and_the_branch_stays", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.wt.errs = []error{errGone}
		h.start()
		h.addTask(continuing(41))
		h.until(h.taskIn(goneTask, model.TaskFailed))
		if got := h.task(goneTask).Branch; got != goneBranch {
			t.Errorf("task branch = %q, want %q", got, goneBranch)
		}
		got := h.events(goneTask, model.EventTaskState)
		if last := got[len(got)-1]; !strings.HasPrefix(last, SpawnFailedDetail) || !strings.Contains(last, goneBranch) {
			t.Errorf("task detail = %q, want the spawn failure naming %s", last, goneBranch)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
		h.stuckQuestion(goneTask)
	})
}

// see SCENARIOS SP-41
func TestSpawnUnansweredBranch(t *testing.T) {
	parallel(t)
	t.Run("SP-41_a_network_error_while_asking_origin_retries_on_the_same_branch", func(t *testing.T) {
		h := newHarness(t, netConfig())
		h.wt.errs = []error{lsRemoteFailed("ssh: Could not resolve hostname github.com: Temporary failure in name resolution")}
		h.start()
		h.addTask(continuing(0))
		h.nextSpawnRetry()
		h.until(h.runIn(RunID(goneTask, 2), model.RunWorking))
		trees := h.wt.prepared()
		if len(trees) != 2 || trees[0] != trees[1] || trees[1].Branch != goneBranch {
			t.Errorf("prepared = %+v, want %s twice", trees, goneBranch)
		}
		if got := h.task(goneTask).Branch; got != goneBranch || h.freshRecorded() != 0 {
			t.Errorf("task branch = %q with %d events, want %q with none", got, h.freshRecorded(), goneBranch)
		}
	})

	t.Run("SP-41_an_auth_error_while_asking_origin_keeps_the_branch", func(t *testing.T) {
		h := newHarness(t, netConfig())
		h.withOwner()
		h.wt.errs = []error{lsRemoteFailed("git@github.com: Permission denied (publickey).")}
		h.start()
		h.addTask(continuing(0))
		h.until(h.taskIn(goneTask, model.TaskFailed))
		if got := h.task(goneTask).Branch; got != goneBranch || h.freshRecorded() != 0 {
			t.Errorf("task branch = %q with %d events, want %q with none", got, h.freshRecorded(), goneBranch)
		}
		if q := h.stuckQuestion(goneTask); len(q.Options) == 0 {
			t.Error("stuck question has no options, want the owner able to resume")
		}
	})
}
