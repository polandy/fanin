package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// addConfirmation stores one pending go confirmation for task.
func addConfirmation(t *testing.T, s *Store, task string) model.Confirmation {
	t.Helper()
	var c model.Confirmation
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		c, err = tx.AddConfirmation(ctx, model.Confirmation{Action: model.ConfirmGo, Task: model.TaskID(task)})
		return err
	})
	return c
}

// see SCENARIOS OA-68
func TestConfirmationAdd(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-68_a_request_stores_a_pending_row_with_an_expiry_and_one_event", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		c := addConfirmation(t, s, holderA)
		want := model.Confirmation{ID: c.ID, Action: model.ConfirmGo, Task: holderA, RequestedAt: t0,
			ExpiresAt: t0.Add(model.ConfirmationTTL), Status: model.ConfirmPending,
			RequestedBy: model.ConfirmOriginAPI, Created: true}
		if d := cmp.Diff(want, c); d != "" || c.ID == "" {
			t.Errorf("confirmation (-want +got):\n%s", d)
		}
		got, err := s.Confirmations(ctx, model.ConfirmPending)
		if err != nil || len(got) != 1 || got[0].ID != c.ID {
			t.Fatalf("Confirmations = %+v %v, want the one row", got, err)
		}
		var n int
		for _, typ := range eventTypes(t, s, holderA) {
			if typ == model.EventConfirmationRequested {
				n++
			}
		}
		if n != 1 {
			t.Errorf("confirmation_requested events = %d, want 1", n)
		}
	})
	t.Run("OA-68_the_same_request_again_returns_the_pending_row", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		first, second := addConfirmation(t, s, holderA), addConfirmation(t, s, holderA)
		if first.ID != second.ID {
			t.Errorf("second request id = %q, want the pending %q", second.ID, first.ID)
		}
	})
	t.Run("OA-68_an_action_that_is_neither_go_nor_cancel_is_invalid", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AddConfirmation(ctx, model.Confirmation{Action: "merge", Task: holderA})
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("AddConfirmation(merge) = %v, want ErrInvalid", err)
		}
	})
}

// see SCENARIOS OA-70, OA-72
func TestConfirmationClose(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-72_a_pending_row_closes_once", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		c := addConfirmation(t, s, holderA)
		closeIt := func() error {
			return s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				return tx.CloseConfirmation(ctx, c.ID, model.ConfirmApproved, "approved")
			})
		}
		if err := closeIt(); err != nil {
			t.Fatalf("first close: %v", err)
		}
		if err := closeIt(); !errors.Is(err, ErrNotPending) {
			t.Errorf("second close = %v, want ErrNotPending", err)
		}
	})
	t.Run("OA-70_a_pending_row_past_its_expiry_reads_as_expired", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, holderA)
		c := addConfirmation(t, s, holderA)
		clk.Advance(model.ConfirmationTTL)
		if got, err := s.Confirmations(ctx, model.ConfirmPending); err != nil || len(got) != 0 {
			t.Errorf("pending after the expiry = %+v %v, want none", got, err)
		}
		got, err := s.Confirmations(ctx, model.ConfirmExpired)
		if err != nil || len(got) != 1 || got[0].ID != c.ID || got[0].Status != model.ConfirmExpired {
			t.Errorf("expired = %+v %v, want %s as expired", got, err, c.ID)
		}
	})
	t.Run("an_unknown_id_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.Confirmation(ctx, "cf-99")
			return err
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("Confirmation(cf-99) = %v, want ErrNotFound", err)
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.Confirmation(ctx, "junk")
			return err
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("Confirmation(junk) = %v, want ErrNotFound", err)
		}
	})
}

// see SCENARIOS OA-74
func TestConfirmationSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	clk := clock.NewManual(t0)
	s := openStore(t, path, clk)
	createTasks(t, s, holderA)
	c := addConfirmation(t, s, holderA)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	again, err := Open(ctx, path, clk)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	closeOnCleanup(t, again)
	got, err := again.Confirmations(ctx, model.ConfirmPending)
	if err != nil || len(got) != 1 {
		t.Fatalf("Confirmations after reopen = %+v %v, want the pending row", got, err)
	}
	c.Created = false // never stored
	if d := cmp.Diff(c, got[0]); d != "" {
		t.Errorf("OA-74 row after the reopen (-want +got):\n%s", d)
	}
}
