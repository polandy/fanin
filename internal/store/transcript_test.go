package store

import (
	"context"
	"errors"
	"github.com/polandy/fanin/internal/cost"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/model"
)

// transcript is a cumulative transcript reading of session sess-1.
func transcript(groups ...model.TranscriptGroup) model.Transcript {
	return model.Transcript{Session: "sess-1", Groups: groups}
}

func addTranscript(t *testing.T, s *Store, tr model.Transcript) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { _, err := tx.AddTranscript(ctx, "r1", tr); return err })
}

func TestTranscriptUsage(t *testing.T) {
	ctx := context.Background()
	opus := func(calls, late, in, cr int64) model.TranscriptGroup {
		return model.TranscriptGroup{Model: usageModelB, Calls: calls, LateCalls: late,
			TokenCount: model.TokenCount{Input: in, CacheRead: cr, Output: calls}}
	}

	t.Run("OB-8_each_reading_books_what_grew_since_the_last_one", func(t *testing.T) {
		s := usageRig(t)
		addTranscript(t, s, transcript(opus(1, 0, 10, 100)))
		addTranscript(t, s, transcript(opus(1, 0, 10, 100)))
		addTranscript(t, s, transcript(opus(3, 1, 12, 500)))
		want := []model.TokenTotal{{Project: project, Shape: model.ShapePR, Model: usageModelB,
			Phase: model.PhaseImplementation, Calls: 1, ModelCalls: 3, LateCalls: 1,
			TokenCount: model.TokenCount{Input: 12, CacheRead: 500, Output: 3}}}
		if diff := cmp.Diff(want, totals(t, s)); diff != "" {
			t.Errorf("totals (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-8_phases_models_and_subagents_book_apart", func(t *testing.T) {
		s := usageRig(t)
		sub := model.TranscriptGroup{Model: usageModelA, Subagent: true, Calls: 2,
			TokenCount: model.TokenCount{Input: 40, Output: 4}}
		addTranscript(t, s, transcript(opus(1, 0, 10, 100), sub))
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.BeginPhase(ctx, "r1", model.PhaseFix, "fix-1")
		})
		addTranscript(t, s, transcript(opus(2, 0, 15, 300), sub))
		want := []model.TokenTotal{
			{Project: project, Shape: model.ShapePR, Model: usageModelA, Phase: model.PhaseImplementation, Calls: 1,
				ModelCalls: 2, Subagent: 44, TokenCount: model.TokenCount{Input: 40, Output: 4}},
			{Project: project, Shape: model.ShapePR, Model: usageModelB, Phase: model.PhaseFix, Calls: 1,
				ModelCalls: 1, TokenCount: model.TokenCount{Input: 5, CacheRead: 200, Output: 1}},
			{Project: project, Shape: model.ShapePR, Model: usageModelB, Phase: model.PhaseImplementation, Calls: 1,
				ModelCalls: 1, TokenCount: model.TokenCount{Input: 10, CacheRead: 100, Output: 1}},
		}
		if diff := cmp.Diff(want, totals(t, s)); diff != "" {
			t.Errorf("totals (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-8_a_new_session_of_the_run_counts_from_zero", func(t *testing.T) {
		s := usageRig(t)
		addTranscript(t, s, transcript(opus(2, 0, 10, 100)))
		addTranscript(t, s, model.Transcript{Session: "sess-2", Groups: []model.TranscriptGroup{opus(1, 0, 1, 1)}})
		if got := totals(t, s); len(got) != 1 || got[0].ModelCalls != 3 || got[0].Input != 11 {
			t.Errorf("totals = %+v, want 3 calls and 11 input over both sessions", got)
		}
	})

	t.Run("OB-8_an_unread_transcript_is_a_missing_reading", func(t *testing.T) {
		s := usageRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.AddUnreadTranscript(ctx, "r1") })
		want := []model.TokenTotal{{Project: project, Shape: model.ShapePR, Model: cost.Unknown, Phase: model.PhaseImplementation,
			Calls: 1, Missing: 1, USDEq: usdOf(0)}}
		if diff := cmp.Diff(want, totals(t, s)); diff != "" {
			t.Errorf("totals (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-8_a_shrinking_transcript_or_unknown_run_is_refused", func(t *testing.T) {
		s := usageRig(t)
		addTranscript(t, s, transcript(opus(2, 0, 10, 100)))
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AddTranscript(ctx, "r1", transcript(opus(1, 0, 10, 100)))
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("shrunk transcript = %v, want ErrInvalid", err)
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AddTranscript(ctx, usageUnknown, transcript(opus(1, 0, 1, 1)))
			return err
		})
		if err == nil {
			t.Error("AddTranscript(unknown run) = nil, want an error")
		}
		if got := totals(t, s); len(got) != 1 || got[0].ModelCalls != 2 {
			t.Errorf("totals = %+v, want only the first reading", got)
		}
	})
}

func TestTaskTokens(t *testing.T) {
	ctx := context.Background()

	t.Run("OB-9_OB-10_per_task_tokens_by_model_with_the_quality_record", func(t *testing.T) {
		s := usageRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, task("two")); err != nil {
				return err
			}
			if err := tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultDonePR, PR: 12}); err != nil {
				return err
			}
			if err := tx.SetRunCounts(ctx, "r1", model.Budget{FixRounds: 2}); err != nil {
				return err
			}
			if _, err := tx.AddTranscript(ctx, "r1", transcript(model.TranscriptGroup{Model: usageModelB, Calls: 4,
				LateCalls: 1, TokenCount: model.TokenCount{Input: 10, CacheRead: 90}})); err != nil {
				return err
			}
			if err := tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: usageTask, Model: usageModelA,
				Phase: model.PhaseReview, Label: "review", TokenCount: model.TokenCount{Input: 5}}); err != nil {
				return err
			}
			for _, v := range []model.ReviewVerdict{model.ReviewNotReady, model.ReviewReady} {
				if err := tx.NoteFirstReview(ctx, usageTask, v); err != nil {
					return err
				}
			}
			for range 2 {
				if err := tx.CountRedCI(ctx, usageTask); err != nil {
					return err
				}
			}
			return nil
		})
		got, err := s.TaskTokens(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		want := []model.TaskTokens{{Project: project, TaskID: usageTask, Title: "title " + usageTask,
			Shape: model.ShapePR, PR: 12,
			ByModel: []model.TokenTotal{
				{Project: project, Shape: model.ShapePR, Model: usageModelA, Calls: 1,
					TokenCount: model.TokenCount{Input: 5}},
				{Project: project, Shape: model.ShapePR, Model: usageModelB, Calls: 1, ModelCalls: 4, LateCalls: 1,
					TokenCount: model.TokenCount{Input: 10, CacheRead: 90}},
			},
			Quality: model.TaskQuality{FirstReview: model.ReviewNotReady, FixRounds: 2, RedCI: 2}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("task tokens (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-9_the_newest_tasks_up_to_the_limit", func(t *testing.T) {
		s, clk := newStore(t)
		for _, id := range []string{"a", "b", "c"} {
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				if err := tx.CreateTask(ctx, task(id)); err != nil {
					return err
				}
				return tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: model.TaskID(id),
					Model: usageModelA, Phase: model.PhasePick, Label: usageLabel, TokenCount: model.TokenCount{Input: 1}})
			})
			clk.Advance(1)
		}
		got, err := s.TaskTokens(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].TaskID != "c" || got[1].TaskID != "b" {
			t.Errorf("task tokens = %+v, want c then b", got)
		}
	})

	t.Run("OB-10_an_unknown_review_verdict_or_task_is_an_error", func(t *testing.T) {
		s := usageRig(t)
		for name, fn := range map[string]func(ctx context.Context, tx *Tx) error{
			"bad verdict":  func(ctx context.Context, tx *Tx) error { return tx.NoteFirstReview(ctx, usageTask, "maybe") },
			"unknown task": func(ctx context.Context, tx *Tx) error { return tx.CountRedCI(ctx, usageUnknown) },
		} {
			if err := s.Transition(ctx, fn); err == nil {
				t.Errorf("%s = nil, want an error", name)
			}
		}
	})

	t.Run("OB-9_an_unreadable_ledger_is_an_error", func(t *testing.T) {
		s := usageRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.TaskTokens(ctx, 1); err == nil {
			t.Error("TaskTokens on a closed store = nil, want an error")
		}
	})
}
