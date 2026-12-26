package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS CH-118, CH-119: an unreadable store is an error of every stack step, never a verdict.
func TestStackUnreadableStore(t *testing.T) {
	const anyRead = "FROM "
	for name, step := range map[string]func(context.Context, *stackRig) error{
		"CH-119_a_pick": func(ctx context.Context, r *stackRig) error {
			_, err := r.s.stackReady(ctx, r.alpha())
			return err
		},
		"CH-118_a_fresh_start": func(ctx context.Context, r *stackRig) error {
			_, _, err := r.s.stackOf(ctx, r.alpha(), freshTask(), nil)
			return err
		},
		"CH-118_a_spawn": func(ctx context.Context, r *stackRig) error {
			_, _, err := r.s.stackStart(ctx, r.alpha(), freshTask())
			return err
		},
		"CH-119_an_admission": func(ctx context.Context, r *stackRig) error {
			_, err := r.s.withoutPredecessor(ctx, r.alpha(), afterTask("a2", "a1"), nil)
			return err
		},
		"CH-119_the_holders": func(ctx context.Context, r *stackRig) error {
			_, err := r.s.markStacks(ctx, r.alpha(), nil)
			return err
		},
		"CH-118_a_run_spec": func(ctx context.Context, r *stackRig) error {
			err := r.s.prepareStacked(ctx, r.alpha(), model.Run{ID: RunID("a9", 1)}, &runtime.RunSpec{})
			return err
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
			failed := 0
			for ; ; failed++ {
				err := r.failedOn(q, anyRead, failed, func(ctx context.Context) error { return step(ctx, r) })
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

// see SCENARIOS CH-118: the predecessor left its gate between the pick and the write of the run.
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
	gone.On = "no-such-task"
	if err := write(gone); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CH-118: an unknown predecessor = %v, want %v", err, store.ErrNotFound)
	}
	r.sql(`UPDATE tasks SET state = 'running' WHERE id = 'a1'`)
	if err := write(st); !errors.Is(err, errStackMoved) {
		t.Errorf("CH-118: writeStack = %v, want %v", err, errStackMoved)
	}
	if runs, err := r.st.Runs(t.Context(), "a9"); err != nil || len(runs) != 0 {
		t.Errorf("CH-118: runs = %v, %v, want none", runs, err)
	}
}
