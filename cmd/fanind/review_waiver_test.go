package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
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
			id, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "t1", Kind: model.QuestionTool, AllowText: true,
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

const keptQ, twiceQ, widenQ = "kept?", "twice?", "widen?"

// TestReviewTaskDecisionsOC68 covers SCENARIOS OC-68: the review reads the decisions the worker took, each once,
// never an overturned one or one of fanind, and an unreadable store is an error.
func TestReviewTaskDecisionsOC68(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	err = st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: "alpha", Title: "x", Shape: model.ShapePR}); err != nil {
			return err
		}
		opts := []model.Option{{Label: "a"}, {Label: "b"}}
		add := func(run model.RunID, q string, chosen int, by string) (string, error) {
			return tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: run, Question: q, Options: opts,
				Chosen: chosen, Why: "w", DecidedBy: by})
		}
		for _, d := range []struct {
			run    model.RunID
			q      string
			chosen int
			by     string
		}{
			{"r1", keptQ, 0, ""},
			{"r2", keptQ, 0, ""},
			{"r2", twiceQ, 0, ""},
			{"r2", twiceQ, 1, ""},
			{"r1", widenQ, 0, model.ActorFanind},
		} {
			if _, err := add(d.run, d.q, d.chosen, d.by); err != nil {
				return err
			}
		}
		id, err := add("r1", "overturned?", 0, "")
		if err != nil {
			return err
		}
		return tx.ResolveDecision(ctx, id, model.DecisionOverturned, "no", "")
	})
	if err != nil {
		t.Fatal(err)
	}
	read := func(t *testing.T) []string {
		t.Helper()
		got, err := taskDecisions(t.Context(), st, "t1")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	count := func(got []string, q string) int {
		n := 0
		for _, g := range got {
			if g == q {
				n++
			}
		}
		return n
	}
	t.Run("OC-68_a_widening_fanind_recorded_is_not_a_worker_decision", func(t *testing.T) {
		got := read(t)
		if count(got, widenQ) != 0 || count(got, keptQ) == 0 {
			t.Errorf("taskDecisions = %v, want the worker's and not fanind's widening", got)
		}
	})
	t.Run("OC-68_identical_records_count_once", func(t *testing.T) {
		if got := read(t); count(got, keptQ) != 1 {
			t.Errorf("taskDecisions = %v, want kept? once", got)
		}
	})
	t.Run("OC-68_one_question_with_two_choices_counts_twice", func(t *testing.T) {
		if got := read(t); count(got, twiceQ) != 2 {
			t.Errorf("taskDecisions = %v, want twice? twice", got)
		}
	})
	t.Run("OC-68_the_live_decisions_of_the_task", func(t *testing.T) {
		if d := cmp.Diff([]string{keptQ, twiceQ, twiceQ}, read(t)); d != "" {
			t.Errorf("taskDecisions (-want +got):\n%s", d)
		}
		if got, err := taskDecisions(t.Context(), nil, "t1"); err != nil || got != nil {
			t.Errorf("taskDecisions(nil store) = %v, %v; want none", got, err)
		}
	})
	t.Run("OC-68_an_unreadable_store_is_an_error", func(t *testing.T) {
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := taskDecisions(t.Context(), st, "t1"); err == nil {
			t.Error("taskDecisions on a closed store = nil, want a store error")
		}
	})
}

// see SCENARIOS OA-22, OC-68
func TestReviewTaskDecisionsAfterCancelOA22(t *testing.T) {
	t.Run("OA-22_OC-68_the_release_a_cancel_records_is_not_a_worker_decision", func(t *testing.T) {
		st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := st.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
		err = st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			for _, task := range []model.Task{
				{ID: "t1", Project: "alpha", Title: "x", Shape: model.ShapePR},
				{ID: "t2", Project: "alpha", Title: "y", Shape: model.ShapePR, After: []model.TaskID{"t1"}},
			} {
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			_, err := tx.AddDecision(ctx, model.Decision{TaskID: "t2", Question: keptQ,
				Options: []model.Option{{Label: "a"}, {Label: "b"}}, Why: "w"})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := owner.New(st, owner.NoDeliverer{}, nil).Cancel(t.Context(), "t1", "", "superseded"); err != nil {
			t.Fatal(err)
		}
		all, err := st.TaskDecisions(t.Context(), "t2")
		if err != nil || len(all) != 2 {
			t.Fatalf("decisions of t2 = %+v, %v; want the worker's and the release", all, err)
		}
		got, err := taskDecisions(t.Context(), st, "t2")
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{keptQ}, got); d != "" {
			t.Errorf("taskDecisions (-want +got):\n%s", d)
		}
	})
}
