package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS CH-78, CH-83 to CH-88: an unreadable store is an error of every stack step, never a verdict.
func TestStackUnreadableStore(t *testing.T) {
	const anyRead = "FROM "
	run := RunID("a2", 1)
	stack := func(r *stackRig) model.RunStack { return r.stack(run) }
	for name, step := range map[string]func(context.Context, *stackRig, model.RunStack) error{
		"CH-88_a_pass": func(ctx context.Context, r *stackRig, _ model.RunStack) error { return r.s.syncStacks(ctx) },
		"CH-79_a_pick": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, err := r.s.stackReady(ctx, r.alpha())
			return err
		},
		"CH-78_a_fresh_start": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, _, err := r.s.stackOf(ctx, r.alpha(), freshTask(), nil)
			return err
		},
		"CH-78_a_spawn": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, _, err := r.s.stackStart(ctx, r.alpha(), freshTask())
			return err
		},
		"CH-78_an_admission": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, err := r.s.withoutPredecessor(ctx, r.alpha(), afterTask("a2", "a1"), nil)
			return err
		},
		"CH-78_the_holders": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, err := r.s.markStacks(ctx, r.alpha(), nil)
			return err
		},
		"CH-85_a_dispatch": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, err := r.s.stackUnlanded(ctx, r.alpha(), afterTask("a2", "a1"))
			return err
		},
		"CH-78_a_run_spec": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, err := r.s.stackSpec(ctx, model.Run{ID: run}, &runtime.RunSpec{})
			return err
		},
		"CH-84_a_report": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, err := r.s.stackHeld(ctx, model.Run{ID: run}, pushedA2)
			return err
		},
		"CH-83_the_state_of_the_run": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, _, err := r.s.stackNow(ctx, run, model.RunWorking)
			return err
		},
		"CH-80_the_predecessor": func(ctx context.Context, r *stackRig, st model.RunStack) error {
			_, _, err := r.s.stackOnNow(ctx, st)
			return err
		},
		"CH-87_a_failed_predecessor": func(ctx context.Context, r *stackRig, _ model.RunStack) error {
			_, err := r.s.stackLost(ctx, model.Task{ID: "a1", State: model.TaskFailed})
			return err
		},
		"CH-85_a_landed_event": func(ctx context.Context, r *stackRig, st model.RunStack) error {
			return r.s.stackChanged(ctx, r.alpha(), model.Event{Type: model.EventStackChanged, TaskID: "a2", RunID: st.RunID,
				Attrs: model.Attrs{model.AttrKind: string(model.StackStepLanded)}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStackRig(t)
			q := &queryFault{}
			r.storeOpts = append(r.storeOpts, store.WithReadHook(q.read))
			r.reopen()
			r.withOwner()
			r.unchecked.Store(true)
			r.stacked()
			st := stack(r)
			failed := 0
			for ; ; failed++ {
				err := r.failedOn(q, anyRead, failed, func(ctx context.Context) error { return step(ctx, r, st) })
				if err == nil {
					break
				}
				if !errors.Is(err, errStoreFault) {
					t.Fatalf("read %d: %v, want %v", failed, err, errStoreFault)
				}
			}
			if failed == 0 {
				t.Error("no read failed the step")
			}
		})
	}
}

// freshTask is a queued PR task after a1 that has no run yet.
func freshTask() model.Task {
	task := afterTask("a9", "a1")
	task.Shape = model.ShapePR
	return task
}

// see SCENARIOS CH-78: the predecessor left its gate between the pick and the write of the run.
func TestStackPredecessorMovedOn(t *testing.T) {
	r := newStackRig(t)
	r.addTask(freshTask())
	st := model.RunStack{TaskID: "a9", Project: projAlpha, On: "a1", Branch: heldBranch, PR: heldPR, Synced: headA, Head: headA}
	write := func(st model.RunStack) error {
		return r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			run := model.Run{ID: RunID("a9", 1), TaskID: "a9", Number: 1, Token: "t"}
			if err := tx.CreateRun(ctx, run); err != nil {
				return err
			}
			return writeStack(ctx, tx, run, st)
		})
	}
	gone := st
	gone.On = "gone"
	if err := write(gone); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CH-78: an unknown predecessor = %v, want %v", err, store.ErrNotFound)
	}
	r.sql(`UPDATE tasks SET state = 'running' WHERE id = 'a1'`)
	if err := write(st); !errors.Is(err, errStackMoved) {
		t.Errorf("CH-78: writeStack = %v, want %v", err, errStackMoved)
	}
	if runs, err := r.st.Runs(t.Context(), "a9"); err != nil || len(runs) != 0 {
		t.Errorf("CH-78: runs = %v, %v, want none", runs, err)
	}
}

// see SCENARIOS CH-80, CH-83, CH-85 to CH-87: a refused write leaves the relation as it was, and the retry ends it.
func TestStackUnwritableStore(t *testing.T) {
	for name, c := range map[string]struct {
		prepare func(*stackRig, model.Run)
		done    func(*stackRig, model.Run) bool
	}{
		"CH-80_a_nudge": {func(r *stackRig, _ model.Run) {
			r.fs.set(func() { r.fs.touched = []string{predFile} })
			r.headAt("a1", headB)
		}, func(r *stackRig, _ model.Run) bool { return r.stackNudges("a2") == 1 }},
		"CH-83_a_report": {func(r *stackRig, run model.Run) { r.report(run, pushedA2) },
			func(r *stackRig, run model.Run) bool { return r.stack(run.ID).Done == headA }},
		"CH-87_a_question": {func(r *stackRig, _ model.Run) { r.cancelTask("a1") },
			func(r *stackRig, _ model.Run) bool { return r.task("a2").State == model.TaskNeedsOwner }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStackRig(t)
			run := r.stacked()
			r.fault("run_stacks", "UPDATE")
			c.prepare(r, run)
			r.until(r.logged(stepFailed))
			if c.done(r, run) {
				t.Fatal("the step went through although the store refused the relation")
			}
			r.clearFault("run_stacks", "UPDATE")
			r.advance(RetryAfter)
			r.until(func() bool { return c.done(r, run) })
		})
	}
}
