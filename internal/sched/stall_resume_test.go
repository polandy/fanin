package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
)

// errTreeGone is a worktree git cannot read.
var errTreeGone = errors.New("fatal: not a git repository")

// headTrees is branch work whose worktrees read head; during runs inside Head before it answers.
type headTrees struct {
	*fakeBranchWork
	mu     sync.Mutex
	head   string
	err    error
	during func()
	asked  []string
}

func (f *headTrees) Head(_ context.Context, tree string) (string, error) {
	offLoop("TreeHeads.Head")
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, tree)
	return f.head, f.err
}

func (f *headTrees) heads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

// stallHarness is a harness with the owner service whose worktrees stand on feat/a1.
func stallHarness(t *testing.T, cfg config.Config) (*harness, *headTrees) {
	t.Helper()
	h := newHarness(t, cfg)
	h.withOwner()
	trees := &headTrees{fakeBranchWork: &fakeBranchWork{rt: h.rt}, head: branchA1}
	h.branches = trees
	return h, trees
}

// startPRTask starts a1 with an open PR, so a no-status block recommends resume (AW-49), on feat/a1.
func (h *harness) startPRTask() model.Run {
	h.t.Helper()
	task := ownerTask("a1")
	task.PR = prNumber
	h.addTask(task)
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	run := h.run(RunID("a1", 1))
	h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, branchA1) })
	return h.run(run.ID)
}

// stopSilently has run stop twice without a status: the continue nudge, then the end of the ladder.
func (h *harness) stopSilently(run model.Run, nudged int) {
	h.t.Helper()
	h.send(run.Worker.Agent, idle())
	h.nudged(run.Worker.Agent, nudged)
	h.send(run.Worker.Agent, idle())
}

// autoResumed is the stall auto_resumed events of task id.
func (h *harness) autoResumed(id model.TaskID) []model.Event {
	h.t.Helper()
	var out []model.Event
	for _, ev := range h.eventsOf(id, model.EventAutoResumed) {
		if ev.Attrs[model.AttrKind] == model.AutoResumeStall {
			out = append(out, ev)
		}
	}
	return out
}

// askedNotResumed waits until a1 asks the owner or is resumed past the want stall resumes, then asserts it asked
// and logged why; a "" why is a block that never weighs the auto-resume.
func (h *harness) askedNotResumed(want int, why string) {
	h.t.Helper()
	h.until(func() bool {
		return h.task("a1").State == model.TaskNeedsOwner || len(h.autoResumed("a1")) > want
	})
	if got := len(h.autoResumed("a1")); got != want {
		h.t.Fatalf("auto_resumed kind=stall = %d, want %d", got, want)
	}
	if got := h.task("a1").State; got != model.TaskNeedsOwner {
		h.t.Errorf("task = %s, want %s", got, model.TaskNeedsOwner)
	}
	if why != "" && !h.logged(why)() {
		h.t.Errorf("log lacks %q after %q", why, StallLeftLog)
	}
}

func TestStallAutoResume(t *testing.T) {
	t.Run("AW-60_a_stall_with_an_intact_worktree_is_resumed_once_by_fanind", func(t *testing.T) {
		h, trees := stallHarness(t, testConfig())
		h.start()
		run := h.startPRTask()
		h.stopSilently(run, 1)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		evs := h.autoResumed("a1")
		if len(evs) != 1 {
			t.Fatalf("auto_resumed kind=stall = %d, want 1", len(evs))
		}
		if ev := evs[0]; !strings.HasPrefix(ev.Detail, StallResumeDetail) || !strings.Contains(ev.Detail, NoStatus) ||
			ev.RunID != run.ID {
			t.Errorf("auto_resumed = %q of run %s, want %q… naming %q of run %s", ev.Detail, ev.RunID,
				StallResumeDetail, NoStatus, run.ID)
		}
		if got := h.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("run 1 = %s, want canceled", got)
		}
		if got := h.questionsOf("a1"); got != 0 {
			t.Errorf("open questions = %d, want none", got)
		}
		if trees.heads() == 0 {
			t.Error("the worktree head was never read")
		}
	})

	t.Run("AW-60_a_second_stall_of_the_same_task_asks_the_owner", func(t *testing.T) {
		h, _ := stallHarness(t, testConfig())
		h.start()
		run := h.startPRTask()
		h.stopSilently(run, 1)
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		second := h.run(RunID("a1", 2))
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, second.ID, branchA1) })
		h.stopSilently(second, 1)
		h.askedNotResumed(1, "second stall")
		if got := len(h.runs("a1")); got != 2 {
			t.Errorf("runs = %d, want 2", got)
		}
	})

	t.Run("AW-60_a_spent_run_budget_asks_the_owner", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h, _ := stallHarness(t, cfg)
		h.start()
		h.stopSilently(h.startPRTask(), 1)
		h.askedNotResumed(0, "run budget spent")
	})

	t.Run("AW-60_a_usage_limit_backoff_blocks_the_auto_resume", func(t *testing.T) {
		h, trees := stallHarness(t, testConfig())
		trees.during = func() {
			h.s.d.Quota.Extend(quota.KindClaude, h.clk.Now().Add(quotaWait))
		}
		h.start()
		h.stopSilently(h.startPRTask(), 1)
		h.askedNotResumed(0, "usage-limit backoff")
	})

	for _, tc := range []struct {
		name string
		head string
		err  error
	}{
		{name: "AW-60_a_broken_worktree_asks_the_owner", err: errTreeGone},
		{name: "AW-60_a_worktree_on_another_branch_asks_the_owner", head: "feat/other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, trees := stallHarness(t, testConfig())
			trees.head, trees.err = tc.head, tc.err
			h.start()
			h.stopSilently(h.startPRTask(), 1)
			h.askedNotResumed(0, "worktree not intact")
		})
	}

	t.Run("AW-60_an_unreadable_branch_asks_the_owner", func(t *testing.T) {
		h, _ := stallHarness(t, testConfig())
		h.up.err = errTreeGone
		h.start()
		run := h.startPRTask()
		h.stopSilently(run, 1)
		h.nudged(run.Worker.Agent, 2)
		h.send(run.Worker.Agent, idle())
		h.askedNotResumed(0, "")
	})

	t.Run("AW-60_nothing_to_keep_asks_the_owner", func(t *testing.T) {
		h, _ := stallHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, branchA1) })
		h.stopSilently(run, 1)
		h.askedNotResumed(0, "")
	})

	t.Run("AW-60_a_stall_after_a_handover_asks_the_owner", func(t *testing.T) {
		h, _ := stallHarness(t, testConfig())
		h.start()
		run := h.startPRTask()
		h.send(run.Worker.Agent, quietStall(""))
		h.nudged(run.Worker.Agent, 1)
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.send(run.Worker.Agent, quietStall("still hangs"))
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		next := h.run(RunID("a1", 2))
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, next.ID, branchA1) })
		h.stopSilently(next, 1)
		h.askedNotResumed(0, "stall after a handover")
	})
}

func TestGitTreeHead(t *testing.T) {
	head := []string{gitBin, "-C", treeA1, "symbolic-ref", "--short", "HEAD"}
	t.Run("AW-60_head_names_the_checked_out_branch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(head, testutil.Reply{Stdout: branchA1 + "\n"})
		got, err := GitBranchWork{Runner: r}.Head(t.Context(), treeA1)
		r.Done()
		if err != nil || got != branchA1 {
			t.Errorf("Head = %q, %v; want %q", got, err, branchA1)
		}
	})

	t.Run("AW-60_a_detached_or_missing_worktree_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(head, testutil.Reply{ExitCode: 128, Stderr: "fatal: ref HEAD is not a symbolic ref"})
		if _, err := (GitBranchWork{Runner: r}).Head(t.Context(), treeA1); err == nil {
			t.Error("Head of a detached worktree = nil error, want one")
		}
	})
}

// see SCENARIOS RH-22
func TestRH22HeadCommitNamesTheCheckedOutCommit(t *testing.T) {
	argv := []string{gitBin, "-C", treeA1, "rev-parse", "--verify", "HEAD^{commit}"}
	r := testutil.NewRecordingRunner(t)
	r.Expect(argv, testutil.Reply{Stdout: "c0ffee\n"})
	r.Expect(argv, testutil.Reply{ExitCode: 128})
	g := GitBranchWork{Runner: r}
	if got, err := g.HeadCommit(t.Context(), treeA1); err != nil || got != "c0ffee" {
		t.Errorf("HeadCommit = %q, %v; want c0ffee", got, err)
	}
	if _, err := g.HeadCommit(t.Context(), treeA1); err == nil {
		t.Error("HeadCommit of an unreadable head = nil, want an error")
	}
	r.Done()
}
