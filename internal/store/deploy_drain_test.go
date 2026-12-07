package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

func deployDrainOf(t *testing.T, s *Store) (DeployDrain, bool) {
	t.Helper()
	d, on, err := s.DeployDrain(context.Background())
	if err != nil {
		t.Fatalf("DeployDrain: %v", err)
	}
	return d, on
}

func drainEvents(t *testing.T, s *Store, typ model.EventType) []model.Event {
	t.Helper()
	evs, err := s.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, e := range evs {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func TestDeployDrain(t *testing.T) {
	const span = 2 * time.Hour
	start := func(t *testing.T, s *Store, span time.Duration) {
		t.Helper()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.StartDeployDrain(ctx, span)
			return err
		})
	}
	// see SCENARIOS DP-17
	t.Run("DP-17_a_drain_stores_its_start_and_deadline_and_records_drain_started", func(t *testing.T) {
		s, _ := newStore(t)
		if _, on := deployDrainOf(t, s); on {
			t.Fatal("a fresh store drains")
		}
		start(t, s, span)
		d, on := deployDrainOf(t, s)
		if want := (DeployDrain{Since: t0, Until: t0.Add(span)}); !on || d != want {
			t.Errorf("DeployDrain = %+v %v, want %+v", d, on, want)
		}
		evs := drainEvents(t, s, model.EventDrainStarted)
		if len(evs) != 1 || evs[0].Project != "" {
			t.Errorf("drain_started events = %+v, want one daemon event", evs)
		}
	})
	t.Run("DP-17_a_second_drain_moves_the_deadline_and_keeps_the_start", func(t *testing.T) {
		s, clk := newStore(t)
		start(t, s, span)
		clk.Advance(time.Hour)
		start(t, s, span)
		d, _ := deployDrainOf(t, s)
		if want := (DeployDrain{Since: t0, Until: t0.Add(time.Hour + span)}); d != want {
			t.Errorf("DeployDrain = %+v, want %+v", d, want)
		}
	})
	t.Run("DP-17_ending_a_drain_clears_it_and_records_drain_ended", func(t *testing.T) {
		s, _ := newStore(t)
		start(t, s, span)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.EndDeployDrain(ctx, DeployDrainExpired) })
		if _, on := deployDrainOf(t, s); on {
			t.Error("drain still on after EndDeployDrain")
		}
		evs := drainEvents(t, s, model.EventDrainEnded)
		if len(evs) != 1 || evs[0].Detail != DeployDrainExpired {
			t.Errorf("drain_ended events = %+v, want one %q", evs, DeployDrainExpired)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.EndDeployDrain(ctx, DeployDrainExpired) })
		if n := len(drainEvents(t, s, model.EventDrainEnded)); n != 1 {
			t.Errorf("drain_ended after a second end = %d, want 1 (no drain, no event)", n)
		}
	})
	t.Run("DP-17_a_reopen_keeps_the_drain", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		s := openStore(t, path, clk)
		start(t, s, span)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := Open(context.Background(), path, clk)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		closeOnCleanup(t, s)
		d, on := deployDrainOf(t, s)
		if d := cmp.Diff(DeployDrain{Since: t0, Until: t0.Add(span)}, d); !on || d != "" {
			t.Errorf("after reopen on=%v (-want +got):\n%s", on, d)
		}
	})
}

func TestDeployDrainFailures(t *testing.T) {
	// see SCENARIOS DP-17
	t.Run("DP-17_a_span_of_zero_or_less_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		for _, span := range []time.Duration{0, -time.Hour} {
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
				_, err := tx.StartDeployDrain(ctx, span)
				return err
			})
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("StartDeployDrain(%s) = %v, want ErrInvalid", span, err)
			}
		}
		if _, on, err := s.DeployDrain(context.Background()); err != nil || on {
			t.Errorf("DeployDrain after refused starts = %v %v, want off", on, err)
		}
	})
	t.Run("DP-17_a_missing_table_is_an_error_not_a_verdict", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.db.ExecContext(context.Background(), `DROP TABLE deploy_drain`); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if _, _, err := s.DeployDrain(ctx); err == nil {
			t.Error("DeployDrain on a broken store = nil, want an error")
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.StartDeployDrain(ctx, time.Hour)
			return err
		})
		if err == nil {
			t.Error("StartDeployDrain on a broken store = nil, want an error")
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.EndDeployDrain(ctx, DeployDrainExpired) })
		if err == nil {
			t.Error("EndDeployDrain on a broken store = nil, want an error")
		}
	})
}
