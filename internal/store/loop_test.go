package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

func loopStates(t *testing.T, s *Store) []LoopState {
	t.Helper()
	got, err := s.LoopStates(context.Background())
	if err != nil {
		t.Fatalf("LoopStates: %v", err)
	}
	return got
}

func TestLoopState(t *testing.T) {
	// see SCENARIOS SP-18, MG-12
	t.Run("SP-18_set_replaces_the_row_and_survives_a_reopen", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		s := openStore(t, path, clk)
		createTasks(t, s, holderA, holderB)
		before, err := s.LastEventSeq(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		first := LoopState{TaskID: holderA, Gate: json.RawMessage(`{"Waits":1}`), Phase: "reading",
			ReviewHead: shaABC, Held: true, GoStands: true, Merging: true}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetLoopState(ctx, first) })
		clk.Advance(time.Minute)
		second := LoopState{TaskID: holderA, Gate: json.RawMessage(`{"Waits":2}`), GoStands: true, ReadyHead: "def", AskedHead: "fed",
			GoHead: shaABC, ReviewFailHead: "def", ReviewFails: 2}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetLoopState(ctx, second); err != nil {
				return err
			}
			return tx.SetLoopState(ctx, LoopState{TaskID: holderB, Merging: true})
		})
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = openStore(t, path, clk)
		second.UpdatedAt = t0.Add(time.Minute)
		// Without a phaser the phase keeps no Merging (RP-52).
		want := []LoopState{second, {TaskID: holderB, UpdatedAt: t0.Add(time.Minute)}}
		if diff := cmp.Diff(want, loopStates(t, s)); diff != "" {
			t.Errorf("LoopStates after a reopen (-want +got):\n%s", diff)
		}
		after, err := s.LastEventSeq(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if after != before {
			t.Errorf("LastEventSeq = %d after the loop writes, want %d: they append no event", after, before)
		}
	})
	t.Run("GH-43_the_gated_head_survives_a_reopen", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		s := openStore(t, path, clock.NewManual(t0))
		createTasks(t, s, holderA)
		l := LoopState{TaskID: holderA, GatedHead: shaABC}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetLoopState(ctx, l) })
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = openStore(t, path, clock.NewManual(t0))
		l.UpdatedAt = t0
		if diff := cmp.Diff([]LoopState{l}, loopStates(t, s)); diff != "" {
			t.Errorf("LoopStates after a reopen (-want +got):\n%s", diff)
		}
	})
	t.Run("SP-18_drop_deletes_the_row_and_a_missing_one_is_fine", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA, holderB)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetLoopState(ctx, LoopState{TaskID: holderA, GoStands: true}); err != nil {
				return err
			}
			return tx.SetLoopState(ctx, LoopState{TaskID: holderB, GoStands: true})
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.DropLoopState(ctx, holderA); err != nil {
				return err
			}
			return tx.DropLoopState(ctx, holderA)
		})
		want := []LoopState{{TaskID: holderB, GoStands: true, UpdatedAt: t0}}
		if diff := cmp.Diff(want, loopStates(t, s)); diff != "" {
			t.Errorf("LoopStates after the drop (-want +got):\n%s", diff)
		}
	})
	t.Run("SP-18_failure_paths", func(t *testing.T) {
		cases := []struct {
			name  string
			state LoopState
			want  error
		}{
			{"no task", LoopState{GoStands: true}, ErrInvalid},
			{caseNoTask, LoopState{TaskID: "task-x", GoStands: true}, nil},
			{"gate state not JSON", LoopState{TaskID: holderA, Gate: json.RawMessage(`{`)}, ErrInvalid},
			{"review fails below zero", LoopState{TaskID: holderA, ReviewFailHead: "fed", ReviewFails: -1}, ErrInvalid},
			{"review fails without a head", LoopState{TaskID: holderA, ReviewFails: 1}, ErrInvalid},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				s, _ := newStore(t)
				createTasks(t, s, holderA)
				err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
					return tx.SetLoopState(ctx, c.state)
				})
				if err == nil || c.want != nil && !errors.Is(err, c.want) {
					t.Errorf("SetLoopState(%+v) = %v, want an error matching %v", c.state, err, c.want)
				}
			})
		}
	})
	t.Run("SP-18_a_gate_state_that_is_not_JSON_is_corrupt", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: holderA, GoStands: true})
		})
		if _, err := s.db.ExecContext(context.Background(), `UPDATE task_loop SET gate_state = '{'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LoopStates(context.Background()); !errors.Is(err, ErrCorrupt) {
			t.Errorf("LoopStates = %v, want ErrCorrupt", err)
		}
	})
	t.Run("WD-16_the_repair_counts_survive_a_reopen_and_a_bad_value_is_corrupt", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, holderA)
		reps := []Repair{{Reason: "no_gate", N: 2, At: t0, Looped: true}, {Reason: "no_timers", N: 1, At: t0}}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: holderA, Repairs: reps})
		})
		got := loopStates(t, s)
		if len(got) != 1 || len(got[0].Repairs) != len(reps) || !got[0].Repairs[0].Equal(reps[0]) ||
			!got[0].Repairs[1].Equal(reps[1]) || got[0].Repairs[0].Equal(reps[1]) {
			t.Errorf("repairs = %+v, want %+v", got, reps)
		}
		if _, err := s.db.ExecContext(context.Background(), `UPDATE task_loop SET repairs = '{'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LoopStates(context.Background()); !errors.Is(err, ErrCorrupt) {
			t.Errorf("LoopStates = %v, want ErrCorrupt", err)
		}
	})
}
