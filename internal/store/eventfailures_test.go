package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

func TestEventFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("RP-32_attempts_count_up_and_survive_a_reopen", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		s := openStore(t, path, clk)
		for want := 1; want <= 3; want++ {
			got, err := s.BumpEventAttempt(ctx, cursorAlpha, 7)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("BumpEventAttempt = %d, want %d", got, want)
			}
		}
		if err := s.RecordEventError(ctx, 7, "boom"); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = openStore(t, path, clk)
		got, err := s.EventFailures(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(map[int64]int{7: 3}, got); diff != "" {
			t.Errorf("EventFailures (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-33_clear_drops_the_row_in_both_forms", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		for _, seq := range []int64{1, 2} {
			if _, err := s.BumpEventAttempt(ctx, cursorAlpha, seq); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.ClearEventFailure(ctx, 1); err != nil {
			t.Fatal(err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.ClearEventFailure(ctx, 2) })
		got, err := s.EventFailures(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("EventFailures = %v, want none", got)
		}
	})

	t.Run("RP-34_unnamed_project_or_seq_is_invalid", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if _, err := s.BumpEventAttempt(ctx, "", 1); !errors.Is(err, ErrInvalid) {
			t.Errorf("BumpEventAttempt without a project = %v, want ErrInvalid", err)
		}
		if _, err := s.BumpEventAttempt(ctx, cursorAlpha, 0); !errors.Is(err, ErrInvalid) {
			t.Errorf("BumpEventAttempt of seq 0 = %v, want ErrInvalid", err)
		}
	})

	t.Run("RP-34_closed_store_fails_every_call", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.BumpEventAttempt(ctx, cursorAlpha, 1); err == nil {
			t.Error("BumpEventAttempt on a closed store = nil, want an error")
		}
		if err := s.RecordEventError(ctx, 1, "x"); err == nil {
			t.Error("RecordEventError on a closed store = nil, want an error")
		}
		if err := s.ClearEventFailure(ctx, 1); err == nil {
			t.Error("ClearEventFailure on a closed store = nil, want an error")
		}
		if _, err := s.EventFailures(ctx); err == nil {
			t.Error("EventFailures on a closed store = nil, want an error")
		}
	})
}
