package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

// The projects whose event cursors the tests write.
const (
	cursorAlpha = "alpha"
	cursorGamma = "gamma"
)

func TestEventCursors(t *testing.T) {
	t.Run("FP-10_set_replaces_the_cursor_and_survives_a_reopen", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		s := openStore(t, path, clk)
		got, err := s.EventCursors(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("EventCursors of a new store = %v, want none", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetEventCursor(ctx, cursorAlpha, 3); err != nil {
				return err
			}
			return tx.SetEventCursor(ctx, cursorGamma, 5)
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetEventCursor(ctx, cursorAlpha, 7) })
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = openStore(t, path, clk)
		got, err = s.EventCursors(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(map[string]int64{cursorAlpha: 7, cursorGamma: 5}, got); diff != "" {
			t.Errorf("EventCursors after a reopen (-want +got):\n%s", diff)
		}
	})
	t.Run("FP-10_invalid_cursor_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		for _, tc := range []struct {
			name    string
			project string
			seq     int64
		}{{"no_project", "", 1}, {"negative_seq", cursorAlpha, -1}} {
			t.Run(tc.name, func(t *testing.T) {
				err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
					return tx.SetEventCursor(ctx, tc.project, tc.seq)
				})
				if !errors.Is(err, ErrInvalid) {
					t.Errorf("SetEventCursor(%q, %d) = %v, want ErrInvalid", tc.project, tc.seq, err)
				}
			})
		}
	})
	t.Run("FP-10_save_writes_the_cursors_without_a_change_signal", func(t *testing.T) {
		s, _ := newStore(t)
		changed := s.Changed()
		if err := s.SaveEventCursors(context.Background(), map[string]int64{cursorAlpha: 4}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-changed:
			t.Error("SaveEventCursors signalled a change")
		default:
		}
		got, err := s.EventCursors(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(map[string]int64{cursorAlpha: 4}, got); diff != "" {
			t.Errorf("EventCursors (-want +got):\n%s", diff)
		}
		err = s.SaveEventCursors(context.Background(), map[string]int64{cursorAlpha: 9, "": 1})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("SaveEventCursors with an empty project = %v, want ErrInvalid", err)
		}
		if got, _ := s.EventCursors(context.Background()); got[cursorAlpha] != 4 {
			t.Errorf("cursor of alpha after a refused save = %d, want 4: the save is one transaction", got[cursorAlpha])
		}
	})
}
