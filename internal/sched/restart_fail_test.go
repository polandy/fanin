package sched

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// loopSched is a scheduler of mergeConfig on st that is never run.
func loopSched(t *testing.T, st *store.Store, clk clock.Clock) *Scheduler {
	t.Helper()
	s, err := New(Deps{Config: mergeConfig(), Store: st, Clock: clk, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// see SCENARIOS SP-18
func TestRestartLoopState(t *testing.T) {
	t.Run("SP-18_the_review_head_and_a_standing_go_are_restored", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		h.addTask(ownerTask("a1"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetLoopState(ctx, store.LoopState{TaskID: "a1", ReviewHead: headFirst, GoStands: true})
		})
		s := loopSched(t, h.st, h.clk)
		if err := s.resume(t.Context()); err != nil {
			t.Fatal(err)
		}
		if s.reviewed["a1"] != headFirst || !s.goAgain["a1"] {
			t.Errorf("reviewed = %q, go = %t; want %q and a standing go", s.reviewed["a1"], s.goAgain["a1"],
				headFirst)
		}
	})

	t.Run("SP-18_a_gate_state_of_another_shape_fails_the_resume", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		h.addTask(ownerTask("a1"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetLoopState(ctx, store.LoopState{TaskID: "a1", Gate: json.RawMessage(`"waits"`)})
		})
		var bad *json.UnmarshalTypeError
		if err := loopSched(t, h.st, h.clk).resume(t.Context()); !errors.As(err, &bad) {
			t.Errorf("resume = %v, want a gate state decode error", err)
		}
	})

	t.Run("SP-18_a_refused_loop_write_rolls_back_its_transition", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		h.addTask(ownerTask("a1"))
		s := loopSched(t, h.st, h.clk)
		s.reviewFails["a1"] = reviewFails{n: 1}
		err := s.transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewFailed, Project: projAlpha, TaskID: "a1"})
			return err
		})
		if !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("transition with a review count without a head = %v, want ErrInvalid", err)
		}
		if got := h.events("a1", model.EventReviewFailed); len(got) != 0 {
			t.Errorf("review_failed events = %q, want none after the rollback", got)
		}
		if _, ok := s.saved["a1"]; ok {
			t.Errorf("saved loop state = %+v, want none after the rollback", s.saved["a1"])
		}
	})

	t.Run("SP-18_an_unreadable_store_fails_the_resume_the_write_and_the_merge_start", func(t *testing.T) {
		clk := clock.NewManual(epoch)
		st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clk)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		s := loopSched(t, st, clk)
		if err := s.resumeLoop(t.Context(), nil, nil); err == nil {
			t.Error("resumeLoop on a closed store = nil, want an error")
		}
		s.goAgain["a1"] = true
		if err := s.flushLoop(t.Context()); err == nil {
			t.Error("flushLoop on a closed store = nil, want an error")
		}
		if err := s.beginMerge(t.Context(), mergeJob{run: model.Run{TaskID: "a1"}}); err == nil || s.inFlight("a1", model.LeaseMerge) {
			t.Errorf("beginMerge on a closed store = %v, merging %t; want an error and no merge", err,
				s.inFlight("a1", model.LeaseMerge))
		}
	})
}
