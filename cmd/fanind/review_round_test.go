package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS OC-48
func TestReviewRound(t *testing.T) {
	open := func(t *testing.T) *store.Store {
		t.Helper()
		st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		err = st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "x", Shape: model.ShapePR})
		})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	t.Run("OC-48_the_round_counts_posted_reviews_not_failed_ones", func(t *testing.T) {
		st := open(t)
		err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			for _, v := range []model.ReviewVerdict{model.ReviewNotReady, model.ReviewFailed, model.ReviewNotReady} {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewResult, Project: project, TaskID: "t1",
					Attrs: model.Attrs{model.AttrVerdict: string(v)}})
				if err != nil {
					return err
				}
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewResult, Project: project, TaskID: "t1",
				Detail: "#42" + sched.HeldDetail, Attrs: model.Attrs{model.AttrVerdict: string(model.ReviewNotReady)}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := reviewRound(t.Context(), st, "t1"); err != nil || got != 3 {
			t.Errorf("reviewRound = %d, %v; want 3", got, err)
		}
	})
	t.Run("OC-48_an_unreadable_store_is_an_error_not_round_one", func(t *testing.T) {
		st := open(t)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := reviewRound(t.Context(), st, "t1"); err == nil {
			t.Error("reviewRound on a closed store succeeded, want a store error")
		}
	})
}
