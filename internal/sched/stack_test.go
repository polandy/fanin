package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	headA    = "aaaaaaa1111"
	headB    = "bbbbbbb2222"
	predFile = "internal/x/pred.go"
)

var errStackGit = errors.New("fatal: bad object")

// fakeStack is a fakeBranchWork that also lists the files of a stacked PR.
type fakeStack struct {
	*fakeBranchWork
	filesErr error
}

func (f *fakeStack) StackFiles(context.Context, config.Project, string, string) ([]string, error) {
	offLoop("StackWork.StackFiles")
	if f.filesErr != nil {
		return nil, f.filesErr
	}
	return []string{predFile}, nil
}

// stackRig is a serial project with chain.stack where a1 gates PR 7 at headA.
type stackRig struct {
	*harness
	fs *fakeStack
}

func newStackRig(t *testing.T, change ...func(*config.Project)) *stackRig {
	t.Helper()
	h := serialHarness(t, true)
	p := &h.cfg.Projects[0]
	p.Chain.Stack = true
	for _, fn := range change {
		fn(p)
	}
	r := &stackRig{harness: h, fs: &fakeStack{fakeBranchWork: &fakeBranchWork{rt: h.rt}}}
	h.branches = r.fs
	h.withOwner()
	h.seedGating("a1")
	r.headAt("a1", headA)
	return r
}

// headAt records head as the PR head the gate read for id.
func (r *stackRig) headAt(id model.TaskID, head string) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetGateRecord(ctx, model.GateRecord{TaskID: id, Phase: model.GatePhaseCI, Since: epoch, ReadAt: r.clk.Now(),
			Reading: model.GateReading{Head: head}})
	})
}

func afterTask(id model.TaskID, after ...model.TaskID) model.Task {
	t := ownerTask(id)
	t.After = after
	return t
}

// stacked starts a2 on a1 and returns its working run.
func (r *stackRig) stacked() model.Run {
	r.t.Helper()
	r.addTask(afterTask("a2", "a1"))
	r.start()
	r.until(r.runIn(RunID("a2", 1), model.RunWorking))
	r.noBackground()
	return r.run(RunID("a2", 1))
}

func (r *stackRig) stack(id model.RunID) model.RunStack {
	r.t.Helper()
	st, ok, err := r.st.RunStack(r.t.Context(), id)
	if err != nil || !ok {
		r.t.Fatalf("RunStack(%s) = %v, %v", id, ok, err)
	}
	return st
}

// see SCENARIOS CH-117, CH-118
func TestStackStart(t *testing.T) {
	t.Run("CH-117_a_task_starts_on_the_head_of_its_gating_predecessor", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		want := model.RunStack{RunID: run.ID, TaskID: "a2", Project: projAlpha, On: "a1", Branch: heldBranch, PR: heldPR,
			Synced: headA, Head: headA}
		if diff := cmp.Diff(want, r.stack(run.ID)); diff != "" {
			t.Errorf("stack (-want +got):\n%s", diff)
		}
		spec := r.startSpec(run.Worker.Agent)
		if spec.From != headA || spec.FromBranch != heldBranch {
			t.Errorf("worktree from %q of %q, want %q of %q", spec.From, spec.FromBranch, headA, heldBranch)
		}
		for _, part := range []string{"a1", heldBranch, predFile, "Never revert", "Open no PR", "`pushed`"} {
			if !strings.Contains(spec.Prompt, part) {
				t.Errorf("prompt lacks %q", part)
			}
		}
		evs, err := r.st.TaskEventsOfType(t.Context(), "a2", model.EventStackChanged)
		if err != nil || len(evs) != 1 || evs[0].Attrs[model.AttrKind] != string(model.StackStarted) {
			t.Errorf("stack_changed events = %v, %v, want one started", evs, err)
		}
	})

	t.Run("CH-117_unreadable_files_of_the_predecessor_do_not_stop_the_start", func(t *testing.T) {
		r := newStackRig(t)
		r.fs.filesErr = errStackGit
		run := r.stacked()
		if got := r.startSpec(run.Worker.Agent).Prompt; !strings.Contains(got, "git diff --name-only") {
			t.Error("the prompt does not say how to list the files")
		}
	})

	held := map[string]func(*stackRig){
		"CH-117_without_chain_stack_it_waits_for_the_merge": func(r *stackRig) {
			r.cfg.Projects[0].Chain.Stack = false
			r.addTask(afterTask("a2", "a1"))
		},
		"CH-117_a_predecessor_without_a_PR_holds_it": func(r *stackRig) {
			r.sql(`UPDATE tasks SET state = 'needs_owner' WHERE id = 'a1'`)
			r.addTask(afterTask("a2", "a1"))
		},
		"CH-117_an_unread_head_holds_it": func(r *stackRig) {
			r.sql(`DELETE FROM task_gate`)
			r.addTask(afterTask("a2", "a1"))
		},
		"CH-118_two_unfinished_after_tasks_hold_it": func(r *stackRig) {
			r.seedPR("b1", model.TaskGating, model.PriorityNormal, 43)
			r.addTask(afterTask("a2", "a1", "b1"))
		},
		"CH-117_a_verified_edge_holds_it": func(r *stackRig) {
			task := afterTask("a2", "a1")
			task.AfterVerified = []model.TaskID{"a1"}
			r.addTask(task)
		},
		"CH-117_a_branch_without_the_stack_reader_never_stacks": func(r *stackRig) {
			r.branches = r.fs.fakeBranchWork
			r.addTask(afterTask("a2", "a1"))
		},
	}
	for name, seed := range held {
		t.Run(name, func(t *testing.T) {
			r := newStackRig(t)
			seed(r)
			r.start()
			r.assertQueued("a2")
		})
	}

	t.Run("CH-117_a_remote_project_never_stacks", func(t *testing.T) {
		r := newStackRig(t)
		r.stacked()
		p := r.alpha()
		if _, ok, err := r.s.stackOf(t.Context(), p, freshTask(), nil); err != nil || !ok {
			t.Fatalf("stackOf on the local project = %v, %v, want a relation", ok, err)
		}
		p.Host = "worker-1"
		if _, ok, err := r.s.stackOf(t.Context(), p, freshTask(), nil); err != nil || ok {
			t.Errorf("stackOf on a remote project = %v, %v, want none", ok, err)
		}
	})

	t.Run("CH-118_a_second_stacked_task_stays_queued", func(t *testing.T) {
		r := newStackRig(t, func(p *config.Project) { p.MaxParallel, p.Serial, p.MaxActivePRs = 4, false, 4 })
		r.stacked()
		r.addTask(afterTask("a3", "a1"))
		r.addTask(afterTask("a4", "a2"))
		r.assertQueued("a3")
		r.assertQueued("a4")
	})
}

// see SCENARIOS CH-78
func TestStackRestart(t *testing.T) {
	t.Run("a_restart_keeps_the_relation_and_the_synced_head", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.headAt("a1", headB)
		want := r.stack(run.ID)
		r.stop()
		r.restartWith(func(*fakeRuntime) { r.withOwner() })
		r.quiet()
		if diff := cmp.Diff(want, r.stack(run.ID)); diff != "" {
			t.Errorf("CH-78: stack after the restart (-want +got):\n%s", diff)
		}
	})
}

// requeue ends the stacked run and queues its task again.
func (r *stackRig) requeue(run model.Run) {
	r.t.Helper()
	timers, err := r.st.ArmedTimers(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	timers = slices.DeleteFunc(timers, func(tm store.Timer) bool { return tm.TaskID != "a2" })
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := disarm(ctx, tx, timers); err != nil {
			return err
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunCanceled, "parked"); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "a2", model.TaskPaused, "parked"); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "a2", model.TaskQueued, "resumed")
	})
}

// see SCENARIOS CH-78
func TestStackQueuedAgain(t *testing.T) {
	t.Run("the_next_run_keeps_the_relation_while_the_predecessor_is_open", func(t *testing.T) {
		r := newStackRig(t)
		r.requeue(r.stacked())
		r.until(r.runIn(RunID("a2", 2), model.RunWorking))
		if st := r.stack(RunID("a2", 2)); st.On != "a1" || st.Synced != headA || st.Ended != "" {
			t.Errorf("CH-78: stack = %+v, want the one of the first run", st)
		}
		if got := r.startSpec(r.run(RunID("a2", 2)).Worker.Agent).Prompt; !strings.Contains(got, "Open no PR") {
			t.Error("CH-78: the prompt of the next run lacks the stack rules")
		}
	})
}
