package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

// eventFailures returns the attempts counted for each event seq.
func (s *Store) eventFailures(ctx context.Context) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, attempts FROM event_failures`)
	if err != nil {
		return nil, err
	}
	all, err := scanAll(rows, func(r scanner) ([2]int64, error) {
		var x [2]int64
		return x, r.Scan(&x[0], &x[1])
	})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int, len(all))
	for _, x := range all {
		out[x[0]] = int(x[1])
	}
	return out, nil
}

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
		got, err := s.eventFailures(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(map[int64]int{7: 3}, got); diff != "" {
			t.Errorf("EventFailures (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-33_cursor_save_and_clear_drop_the_row", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		for _, seq := range []int64{1, 2} {
			if _, err := s.BumpEventAttempt(ctx, cursorAlpha, seq); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.SaveEventCursors(ctx, map[string]int64{cursorAlpha: 1}); err != nil {
			t.Fatal(err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.ClearEventFailure(ctx, 2) })
		got, err := s.eventFailures(ctx)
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
		if err := s.SaveEventCursors(ctx, map[string]int64{cursorAlpha: 1}); err == nil {
			t.Error("SaveEventCursors on a closed store = nil, want an error")
		}
		if err := s.ReleaseEventAttempt(ctx, 1); err == nil {
			t.Error("ReleaseEventAttempt on a closed store = nil, want an error")
		}
	})

	t.Run("RP-35_a_released_attempt_is_given_back_and_the_last_one_drops_the_row", func(t *testing.T) {
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		for range 2 {
			if _, err := s.BumpEventAttempt(ctx, cursorAlpha, 9); err != nil {
				t.Fatal(err)
			}
		}
		for _, want := range []map[int64]int{{9: 1}, {}} {
			if err := s.ReleaseEventAttempt(ctx, 9); err != nil {
				t.Fatal(err)
			}
			got, err := s.eventFailures(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("event_failures (-want +got):\n%s", diff)
			}
		}
	})
}
