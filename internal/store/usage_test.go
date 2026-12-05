package store

import (
	"context"
	"github.com/polandy/fanin/internal/cost"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/model"
)

// Shared values of the token ledger tests.
const (
	usageTask    = "one"
	usageUnknown = "nope"
	usageModelA  = "haiku"
	usageModelB  = "opus"
	usageLabel   = "pick"
)

func usageRig(t *testing.T) *Store {
	t.Helper()
	s, _ := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task(usageTask)); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: usageTask, Number: 1})
	})
	return s
}

func totals(t *testing.T, s *Store) []model.TokenTotal {
	t.Helper()
	got, err := s.TokenTotals(context.Background())
	if err != nil {
		t.Fatalf("TokenTotals: %v", err)
	}
	return got
}

func TestTokenUsage(t *testing.T) {
	ctx := context.Background()

	t.Run("OB-6_headless_calls_group_by_project_shape_model_and_phase", func(t *testing.T) {
		s := usageRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, u := range []model.TokenUsage{
				{Project: project, TaskID: usageTask, Model: usageModelA, Phase: model.PhasePick, Label: usageLabel,
					TokenCount: model.TokenCount{Input: 10, CacheRead: 100, Output: 5}},
				{Project: project, TaskID: usageTask, Model: usageModelA, Phase: model.PhasePick, Label: usageLabel,
					TokenCount: model.TokenCount{Input: 1, Output: 1}},
				{Project: project, TaskID: usageTask, Model: usageModelB, Phase: model.PhaseReview, Label: "review of r#1",
					TokenCount: model.TokenCount{CacheCreation: 7}},
			} {
				if err := tx.AddTokenUsage(ctx, u); err != nil {
					return err
				}
			}
			return nil
		})
		want := []model.TokenTotal{
			{Project: project, Shape: model.ShapePR, Model: usageModelA, Phase: model.PhasePick, Calls: 2,
				TokenCount: model.TokenCount{Input: 11, CacheRead: 100, Output: 6}},
			{Project: project, Shape: model.ShapePR, Model: usageModelB, Phase: model.PhaseReview, Calls: 1,
				TokenCount: model.TokenCount{CacheCreation: 7}},
		}
		if diff := cmp.Diff(want, totals(t, s)); diff != "" {
			t.Errorf("totals (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-6_a_call_without_a_usage_reading_counts_as_missing_not_zero", func(t *testing.T) {
		s := usageRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: usageTask, Model: usageModelA,
				Phase: model.PhasePlan, Label: "plan", Missing: 1})
		})
		want := []model.TokenTotal{{Project: project, Shape: model.ShapePR, Model: usageModelA, Phase: model.PhasePlan,
			Calls: 1, Missing: 1, USDEq: usdOf(0)}}
		if diff := cmp.Diff(want, totals(t, s)); diff != "" {
			t.Errorf("totals (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-6_worker_tokens_split_by_phase_around_each_nudge", func(t *testing.T) {
		s := usageRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.AddWorkerTokens(ctx, "r1", 100, 10); err != nil {
				return err
			}
			if err := tx.BeginPhase(ctx, "r1", model.PhaseFix, "fix-1"); err != nil {
				return err
			}
			if err := tx.AddWorkerTokens(ctx, "r1", 30, 3); err != nil {
				return err
			}
			if err := tx.AddWorkerTokens(ctx, "r1", 20, 2); err != nil {
				return err
			}
			if err := tx.BeginPhase(ctx, "r1", model.PhaseNudge, "nudge-continue"); err != nil {
				return err
			}
			return tx.AddWorkerTokens(ctx, "r1", 5, 1)
		})
		want := []model.TokenTotal{
			{Project: project, Shape: model.ShapePR, Model: cost.Unknown, Phase: model.PhaseFix, Calls: 1,
				TokenCount: model.TokenCount{Input: 50, Output: 5}},
			{Project: project, Shape: model.ShapePR, Model: cost.Unknown, Phase: model.PhaseImplementation, Calls: 1,
				TokenCount: model.TokenCount{Input: 100, Output: 10}},
			{Project: project, Shape: model.ShapePR, Model: cost.Unknown, Phase: model.PhaseNudge, Calls: 1,
				TokenCount: model.TokenCount{Input: 5, Output: 1}},
		}
		got := totals(t, s)
		if diff := cmp.Diff(want, got, sortTotals()); diff != "" {
			t.Errorf("totals (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-6_a_phase_left_without_any_reading_is_reported_missing", func(t *testing.T) {
		s := usageRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.BeginPhase(ctx, "r1", model.PhaseNudge, "nudge-stall"); err != nil {
				return err
			}
			// No reading arrives during the nudge, then the next nudge starts.
			return tx.BeginPhase(ctx, "r1", model.PhaseNudge, "nudge-continue")
		})
		var missing int
		for _, g := range totals(t, s) {
			missing += g.Missing
			if g.Total() != 0 {
				t.Errorf("group %+v has tokens, want zero with the gap reported", g)
			}
		}
		// The unread implementation phase and the unread stall nudge.
		if missing != 2 {
			t.Errorf("missing readings = %d, want 2", missing)
		}
	})

	t.Run("OB-6_an_entry_without_project_phase_or_label_or_of_an_unknown_task_is_an_error", func(t *testing.T) {
		s := usageRig(t)
		for _, u := range []model.TokenUsage{
			{Phase: model.PhasePick, Label: usageLabel},
			{Project: project, Label: usageLabel},
			{Project: project, Phase: model.PhasePick},
			{Project: project, TaskID: usageUnknown, Phase: model.PhasePick, Label: usageLabel},
		} {
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.AddTokenUsage(ctx, u) })
			if err == nil {
				t.Errorf("AddTokenUsage(%+v) = nil, want an error", u)
			}
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.BeginPhase(ctx, usageUnknown, model.PhaseNudge, "nudge")
		})
		if err == nil {
			t.Error("BeginPhase(unknown run) = nil, want an error")
		}
	})

	t.Run("OB-6_an_unknown_run_is_an_error", func(t *testing.T) {
		s := usageRig(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.AddWorkerTokens(ctx, usageUnknown, 1, 1) })
		if err == nil {
			t.Error("AddWorkerTokens(unknown run) = nil, want an error")
		}
	})
}

func TestTokenTotalsClosedStore(t *testing.T) {
	t.Run("OB-6_an_unreadable_ledger_is_an_error_not_an_empty_total", func(t *testing.T) {
		s := usageRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.TokenTotals(context.Background()); err == nil {
			t.Error("TokenTotals on a closed store = nil, want an error")
		}
	})
}

func sortTotals() cmp.Option {
	return cmp.Transformer("sort", func(in []model.TokenTotal) []model.TokenTotal {
		out := append([]model.TokenTotal(nil), in...)
		for i := range out {
			for j := i + 1; j < len(out); j++ {
				if out[j].Phase < out[i].Phase {
					out[i], out[j] = out[j], out[i]
				}
			}
		}
		return out
	})
}
