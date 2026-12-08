package api

import (
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// TestBoardWaitKind covers the planned and stuck waits of the board (SCENARIOS BR-10).
func TestBoardWaitKind(t *testing.T) {
	cases := []struct {
		name, id  string
		inWaiting bool
		kind, on  string
	}{
		{"BR-10_a_task_behind_an_open_after_task_is_planned", "n1", false, string(model.WaitPlanned), "anchor"},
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
