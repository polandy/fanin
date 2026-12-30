package main

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// The heads of the review history fixtures.
const (
	pastHead    = "aaaaaaa"
	carriedHead = "bbbbbbb"
	failedHead  = "ccccccc"
)

// see SCENARIOS OC-88
func TestReviewReadingOC88(t *testing.T) {
	t.Run("OC-88_the_outcome_names_the_earlier_head_of_a_new_part_or_a_carry", func(t *testing.T) {
		for _, tc := range []struct {
			res  review.Result
			want sched.ReviewReading
		}{
			{review.Result{Kind: model.ReviewNewPart, Since: pastHead, Decisions: "k1", Base: baseBranch,
				MergeBase: failedHead}, sched.ReviewReading{Kind: model.ReviewNewPart, Earlier: pastHead, Decisions: "k1",
				Base: baseBranch, MergeBase: failedHead}},
			{review.Result{Kind: model.ReviewCarried, ReviewedHead: carriedHead},
				sched.ReviewReading{Kind: model.ReviewCarried, Earlier: carriedHead}},
			{review.Result{Kind: model.ReviewWhole, Fallback: review.FallbackShare},
				sched.ReviewReading{Kind: model.ReviewWhole, Fallback: review.FallbackShare}},
		} {
			if got := readingOf(tc.res); got != tc.want {
				t.Errorf("readingOf(%+v) = %+v, want %+v", tc.res, got, tc.want)
			}
		}
	})
	t.Run("OC-88_the_recorded_outcome_carries_what_the_review_read", func(t *testing.T) {
		res := review.Result{HeadSHA: carriedHead, Verdict: review.Ready, Kind: model.ReviewNewPart, Since: pastHead,
			Decisions: "k1"}
		got := outcomeOf(res)
		want := sched.ReviewReading{Kind: model.ReviewNewPart, Earlier: pastHead, Decisions: "k1"}
		if got.Reading != want || got.Head != carriedHead || got.Verdict != model.ReviewReady {
			t.Errorf("outcomeOf(%+v) = %+v, want head %s, ready and reading %+v", res, got, carriedHead, want)
		}
	})
	t.Run("OC-88_guard_paths_and_the_owner_list_reach_the_review_config", func(t *testing.T) {
		p := config.Project{Quality: &config.Quality{GuardPaths: []string{"scripts/guard.sh"}}}
		p.Gate.OwnerPathsFile = "OWNERS.txt"
		got, err := reviewConfig(p)
		if err != nil || !slices.Equal(got.GuardPaths, p.Quality.GuardPaths) || got.OwnerPathsFile != "OWNERS.txt" {
			t.Errorf("config = %+v, %v; want the guard paths and the owner list", got, err)
		}
	})
}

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
		if got, _, err := reviewRound(t.Context(), st, "t1"); err != nil || got != 3 {
			t.Errorf("reviewRound = %d, %v; want 3", got, err)
		}
	})
	t.Run("OC-88_the_history_lists_posted_reviews_with_what_they_read", func(t *testing.T) {
		st := open(t)
		err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			for _, a := range []model.Attrs{
				{model.AttrVerdict: string(model.ReviewReady), model.AttrHead: pastHead},
				{model.AttrVerdict: string(model.ReviewFailed), model.AttrHead: failedHead},
				{model.AttrVerdict: string(model.ReviewReady), model.AttrHead: carriedHead,
					model.AttrReviewKind: string(model.ReviewNewPart), model.AttrDecisionsKey: "k1",
					model.AttrBaseBranch: baseBranch, model.AttrMergeBase: failedHead, model.AttrEarlierHead: pastHead},
			} {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewResult, Project: project, TaskID: "t1",
					Attrs: a}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		_, got, err := reviewRound(t.Context(), st, "t1")
		want := []review.PastReview{{Head: pastHead}, {Head: carriedHead, Kind: model.ReviewNewPart, Decisions: "k1",
			Base: baseBranch, MergeBase: failedHead, Earlier: pastHead}}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("history = %+v, %v; want %+v", got, err, want)
		}
	})
	t.Run("OC-48_an_unreadable_store_is_an_error_not_round_one", func(t *testing.T) {
		st := open(t)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := reviewRound(t.Context(), st, "t1"); err == nil {
			t.Error("reviewRound on a closed store succeeded, want a store error")
		}
	})
}
