package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS OC-20
func TestReviewWaivers(t *testing.T) {
	open := func(t *testing.T) *store.Store {
		t.Helper()
		st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		err = st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t1", Project: "alpha", Title: "x", Shape: model.ShapePR})
		})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	ask := func(t *testing.T, st *store.Store, q, answer string, by model.AnsweredBy) {
		t.Helper()
		err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			id, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: "t1", Kind: model.QuestionTool, AllowText: true,
				Question: q, Options: []model.Option{{Label: "Waive it"}, {Label: "Fix it"}}})
			if err != nil || answer == "" {
				return err
			}
			return tx.AnswerQuestion(ctx, id, answer, by)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Run("OC-20_an_answered_question_of_the_task_is_a_waiver_and_an_open_or_auto_closed_one_is_not", func(t *testing.T) {
		st := open(t)
		ask(t, st, "Waive test-first?", "Waive it", model.AnsweredByOwner)
		ask(t, st, "Still open?", "", "")
		ask(t, st, "Closed by fanin?", "worker ended", model.AnsweredByFanin)
		got, err := taskWaivers(t.Context(), st, "t1")
		if err != nil {
			t.Fatal(err)
		}
		want := []review.Waiver{{Question: "Waive test-first?", Answer: "Waive it"}}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("waivers (-want +got):\n%s", d)
		}
	})
	t.Run("OC-20_an_unreadable_store_is_an_error_not_no_waivers", func(t *testing.T) {
		st := open(t)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := taskWaivers(t.Context(), st, "t1"); err == nil || errors.Is(err, context.Canceled) {
			t.Errorf("taskWaivers on a closed store = %v, want a store error", err)
		}
	})
}
