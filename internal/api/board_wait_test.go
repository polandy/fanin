package api

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestBoardWaitKind covers the planned and stuck waits of the board (SCENARIOS BR-10).
func TestBoardWaitKind(t *testing.T) {
	cases := []struct {
		name, id  string
		inWaiting bool
		kind, on  string
	}{
		{"BR-10_a_task_behind_a_held_after_task_is_stuck", "n1", false, string(model.WaitStuck), "anchor"},
		{"BR-10_a_task_behind_a_failed_task_is_stuck", "s1", true, string(model.WaitStuck), "failed f1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newFleetEnv(t, nil)
			fillBoard(t, e)
			b := boardOf(t, snapshot(t, e), projAlpha)
			list := b.Next
			if c.inWaiting {
				list = b.Waiting
			}
			i := slices.IndexFunc(list, func(x wire.BoardTask) bool { return x.ID == c.id })
			if i < 0 {
				t.Fatalf("%s is not on the board: next %+v, waiting %+v", c.id, b.Next, b.Waiting)
			}
			if got := list[i]; got.WaitKind != c.kind || got.WaitOn != c.on {
				t.Errorf("%s = wait_kind %q wait_on %q, want %q and %q", c.id, got.WaitKind, got.WaitOn, c.kind, c.on)
			}
		})
	}

	t.Run("BR-10_a_task_behind_a_running_predecessor_is_planned", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "pa", Project: projAlpha, Title: "pa", Shape: model.ShapePR}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "pa", model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.CreateTask(ctx, model.Task{ID: "pb", Project: projAlpha, Title: "pb", Shape: model.ShapePR,
				After: []model.TaskID{"pa"}})
		})
		b := boardOf(t, snapshot(t, e), projAlpha)
		i := slices.IndexFunc(b.Next, func(x wire.BoardTask) bool { return x.ID == "pb" })
		if i < 0 {
			t.Fatalf("next has no pb: %+v", b.Next)
		}
		if got := b.Next[i]; got.WaitKind != string(model.WaitPlanned) || got.WaitOn != "pa" {
			t.Errorf("pb = wait_kind %q wait_on %q, want planned and pa", got.WaitKind, got.WaitOn)
		}
	})

	t.Run("BR-10_a_task_behind_an_open_predecessor_nothing_drives_is_stuck", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fillBoard(t, e)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "u1", Project: projAlpha, Title: "title u1", Shape: model.ShapePR,
				After: []model.TaskID{"p1"}})
		})
		snap := snapshot(t, e)
		b := boardOf(t, snap, projAlpha)
		i := slices.IndexFunc(b.Next, func(x wire.BoardTask) bool { return x.ID == "u1" })
		if i < 0 {
			t.Fatalf("next has no u1: %+v", b.Next)
		}
		got := b.Next[i]
		if got.WaitKind != string(model.WaitStuck) || got.WaitOn != "p1" {
			t.Errorf("u1 = wait_kind %q wait_on %q, want stuck and p1: p1 is paused", got.WaitKind, got.WaitOn)
		}
		j := slices.IndexFunc(snap.Tasks, func(x wire.Task) bool { return x.ID == "u1" })
		if w := snap.Tasks[j].Waiting; w == nil || w.WaitKind != got.WaitKind {
			t.Errorf("board class %q differs from waiting %+v", got.WaitKind, w)
		}
	})

	t.Run("BR-10_a_task_that_is_not_blocked_has_no_wait_kind", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fillBoard(t, e)
		b := boardOf(t, snapshot(t, e), projAlpha)
		for _, x := range slices.Concat(b.Next, b.Waiting, b.Decisions) {
			if !x.Blocked && (x.WaitKind != "" || x.WaitOn != "") {
				t.Errorf("%s = %+v, want no wait_kind: it is not blocked", x.ID, x)
			}
			if x.Blocked && x.WaitKind == "" {
				t.Errorf("%s is blocked without a wait_kind: %+v", x.ID, x)
			}
		}
	})
}
