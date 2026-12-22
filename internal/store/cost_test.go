package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	costOpus    = "claude-opus-5-5"
	costMystery = "mystery"
	costPlan    = "plan"
	costSonnet  = "claude-sonnet-5-5"
)

// costTable prices opus at 4/5/0.2/20 from 2026-11-01 and at half from 2026-12-01.
func costTable() model.CostTable {
	day := func(s string) time.Time {
		d, err := time.Parse(model.PriceDateLayout, s)
		if err != nil {
			panic(err)
		}
		return d
	}
	return model.CostTable{
		Aliases: map[string]string{usageModelB: costOpus, "sonnet": costSonnet},
		Prices: []model.ListPrice{
			{Model: costOpus, From: day("2026-11-01"), Input: 4, CacheWrite: 5, CacheRead: 0.2, Output: 20},
			{Model: costOpus, From: day("2026-12-01"), Input: 2, CacheWrite: 2.5, CacheRead: 0.1, Output: 10},
		},
	}
}

var costStart = time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)

func costRig(t *testing.T, tab *model.CostTable) (*Store, *clock.Manual) {
	t.Helper()
	clk := clock.NewManual(costStart)
	path := filepath.Join(t.TempDir(), "fanin.db")
	seedFresh(t, path)
	s, err := Open(context.Background(), path, clk, WithCost(func() model.CostTable { return *tab }))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closeOnCleanup(t, s)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task(usageTask)); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: usageTask, Number: 1})
	})
	return s, clk
}

func book(t *testing.T, s *Store, u model.TokenUsage) {
	t.Helper()
	u.Project, u.TaskID = project, usageTask
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.AddTokenUsage(ctx, u) })
}

func usdOf(v float64) *float64 { return &v }

var million = model.TokenCount{Input: 1_000_000, CacheCreation: 1_000_000, CacheRead: 1_000_000, Output: 1_000_000}

func TestLedgerCost(t *testing.T) {
	t.Run("OB-12_a_row_books_the_normalised_model", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		book(t, s, model.TokenUsage{Model: usageModelB, Phase: model.PhasePick, Label: usageLabel, TokenCount: model.TokenCount{Input: 1}})
		book(t, s, model.TokenUsage{Model: costMystery, Phase: model.PhasePlan, Label: costPlan, TokenCount: model.TokenCount{Input: 1}})
		book(t, s, model.TokenUsage{Phase: model.PhaseReview, Label: "review", Missing: 1})
		var got []string
		for _, g := range totals(t, s) {
			got = append(got, g.Model)
		}
		want := []string{costOpus, costMystery, model.UnknownModel}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("models (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-12_an_alias_and_its_full_name_grow_one_worker_row", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		for _, m := range []string{usageModelB, costOpus} {
			book(t, s, model.TokenUsage{RunID: "r1", Model: m, Phase: model.PhaseImplementation,
				Label: string(model.PhaseImplementation), TokenCount: model.TokenCount{Input: 5}})
		}
		got := totals(t, s)
		if len(got) != 1 || got[0].Model != costOpus || got[0].Calls != 1 || got[0].Input != 10 {
			t.Errorf("totals = %+v, want one claude-opus-5-5 row of 10 input tokens", got)
		}
	})

	t.Run("OB-13_a_row_carries_the_usd_eq_of_the_price_in_force", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		book(t, s, model.TokenUsage{Model: usageModelB, Phase: model.PhasePick, Label: usageLabel, TokenCount: million})
		if got := totals(t, s)[0].USDEq; got == nil || *got != 29.2 {
			t.Errorf("USDEq = %v, want 29.2", got)
		}
	})

	t.Run("OB-13_a_5_6_row_prices_from_its_day_and_older_ids_keep_their_price", func(t *testing.T) {
		const newOpus = "claude-opus-5-6"
		tab := costTable()
		tab.Prices = append(tab.Prices, model.ListPrice{Model: newOpus, From: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC),
			Input: 4, CacheWrite: 5, CacheRead: 0.2, Output: 20})
		s, clk := costRig(t, &tab)
		book(t, s, model.TokenUsage{Model: costOpus, Phase: model.PhasePick, Label: usageLabel, TokenCount: million})
		clk.Advance(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC).Sub(costStart))
		book(t, s, model.TokenUsage{Model: newOpus, Phase: model.PhasePlan, Label: costPlan, TokenCount: million})
		book(t, s, model.TokenUsage{Model: costMystery, Phase: model.PhaseReview, Label: "review", TokenCount: million})
		got := map[string]*float64{}
		for _, g := range totals(t, s) {
			got[g.Model] = g.USDEq
		}
		want := map[string]*float64{costOpus: usdOf(29.2), newOpus: usdOf(29.2), costMystery: nil}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("USD-eq per model (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-13_a_price_change_on_its_day_leaves_earlier_rows_alone", func(t *testing.T) {
		tab := costTable()
		s, clk := costRig(t, &tab)
		book(t, s, model.TokenUsage{Model: usageModelB, Phase: model.PhasePick, Label: "before", TokenCount: million})
		clk.Advance(time.Hour)
		book(t, s, model.TokenUsage{Model: usageModelB, Phase: model.PhasePick, Label: "after", TokenCount: million})
		got := totals(t, s)[0].USDEq
		if got == nil || *got < 43.8-1e-9 || *got > 43.8+1e-9 {
			t.Errorf("USDEq = %v, want 29.2 + 14.6", got)
		}
	})

	t.Run("OB-13_a_growing_worker_row_prices_each_delta_on_its_day", func(t *testing.T) {
		tab := costTable()
		s, clk := costRig(t, &tab)
		u := model.TokenUsage{RunID: "r1", Model: usageModelB, Phase: model.PhaseImplementation,
			Label: string(model.PhaseImplementation), TokenCount: million}
		book(t, s, u)
		clk.Advance(time.Hour)
		book(t, s, u)
		got := totals(t, s)[0].USDEq
		if got == nil || *got < 43.8-1e-9 || *got > 43.8+1e-9 {
			t.Errorf("USDEq = %v, want 29.2 + 14.6", got)
		}
	})

	t.Run("OB-13_an_unpriced_model_has_no_usd_eq_never_zero", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		book(t, s, model.TokenUsage{Model: costMystery, Phase: model.PhasePick, Label: usageLabel, TokenCount: million})
		if got := totals(t, s)[0].USDEq; got != nil {
			t.Errorf("USDEq = %v, want nil", *got)
		}
	})

	t.Run("OB-13_a_group_with_one_unpriced_row_has_no_sum", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		book(t, s, model.TokenUsage{Model: usageModelB, Phase: model.PhasePick, Label: "a", TokenCount: million})
		book(t, s, model.TokenUsage{Model: usageModelB, Phase: model.PhasePick, Label: "b", TokenCount: million})
		tab.Prices = nil
		book(t, s, model.TokenUsage{Model: usageModelB, Phase: model.PhasePick, Label: "c", TokenCount: million})
		if got := totals(t, s)[0].USDEq; got != nil {
			t.Errorf("USDEq = %v, want nil", *got)
		}
	})

	t.Run("OB-13_a_row_without_tokens_costs_nothing", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		book(t, s, model.TokenUsage{Model: costMystery, Phase: model.PhasePlan, Label: costPlan, Missing: 1})
		if got := totals(t, s)[0].USDEq; got == nil || *got != 0 {
			t.Errorf("USDEq = %v, want 0", got)
		}
	})

	t.Run("OB-13_the_per_task_models_carry_the_usd_eq", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		book(t, s, model.TokenUsage{Model: usageModelB, Phase: model.PhasePick, Label: usageLabel, TokenCount: million})
		book(t, s, model.TokenUsage{Model: costMystery, Phase: model.PhasePlan, Label: costPlan, TokenCount: million})
		tasks, err := s.TaskTokens(context.Background(), 10)
		if err != nil || len(tasks) != 1 {
			t.Fatalf("TaskTokens = %v, %v", tasks, err)
		}
		got := map[string]*float64{}
		for _, m := range tasks[0].ByModel {
			got[m.Model] = m.USDEq
		}
		if got[costOpus] == nil || *got[costOpus] != 29.2 || got[costMystery] != nil {
			t.Errorf("per-model USD-eq = %v, want opus 29.2 and mystery nil", got)
		}
	})
}

// rawRow inserts a ledger row as an older fanind wrote it: raw model name, no usd_eq.
func rawRow(t *testing.T, s *Store, id int, m, phase, label string, at time.Time, in int64) {
	t.Helper()
	_, err := s.db.ExecContext(context.Background(), `INSERT INTO token_usage (id, project, task_id, run_id, shape, model,
		phase, label, input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens, missing, at)
		VALUES (?, ?, ?, 'r1', 'pr', ?, ?, ?, ?, 0, 0, 0, 0, ?)`, id, project, usageTask, m, phase, label, in, toDB(at))
	if err != nil {
		t.Fatalf("insert row %d: %v", id, err)
	}
}

func TestBackfillCost(t *testing.T) {
	ctx := context.Background()
	impl := string(model.PhaseImplementation)
	nov := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	dec := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	t.Run("OB-14_old_rows_get_the_normalised_model_and_the_usd_eq_of_their_day", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		rawRow(t, s, 1, usageModelB, "pick", usageLabel, nov, 1_000_000)
		rawRow(t, s, 2, "", "plan", costPlan, dec, 1_000_000)
		rawRow(t, s, 3, "claude-opus-5-5", "review", "review", dec, 1_000_000)
		res, err := s.BackfillCost(ctx)
		if err != nil {
			t.Fatalf("BackfillCost: %v", err)
		}
		if want := (CostBackfill{Renamed: 2, Priced: 2}); res != want {
			t.Errorf("result = %+v, want %+v", res, want)
		}
		usd := map[string]*float64{}
		for _, g := range totals(t, s) {
			usd[g.Model+"/"+string(g.Phase)] = g.USDEq
		}
		want := map[string]*float64{costOpus + "/pick": usdOf(4), model.UnknownModel + "/plan": nil,
			costOpus + "/review": usdOf(2)}
		if diff := cmp.Diff(want, usd); diff != "" {
			t.Errorf("USD-eq per group (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-14_worker_rows_that_meet_after_normalising_merge", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		rawRow(t, s, 1, usageModelB, "implementation", impl, nov, 1_000_000)
		rawRow(t, s, 2, "claude-opus-5-5", "implementation", impl, dec, 1_000_000)
		if _, err := s.BackfillCost(ctx); err != nil {
			t.Fatalf("BackfillCost: %v", err)
		}
		got := totals(t, s)
		if len(got) != 1 || got[0].Calls != 1 || got[0].Input != 2_000_000 {
			t.Fatalf("totals = %+v, want one row of 2M input tokens", got)
		}
		if got[0].USDEq == nil || *got[0].USDEq != 6 {
			t.Errorf("USDEq = %v, want 4 + 2", got[0].USDEq)
		}
	})

	t.Run("OB-14_a_second_run_changes_nothing", func(t *testing.T) {
		tab := costTable()
		s, _ := costRig(t, &tab)
		rawRow(t, s, 1, usageModelB, "pick", usageLabel, nov, 1_000_000)
		if _, err := s.BackfillCost(ctx); err != nil {
			t.Fatalf("BackfillCost: %v", err)
		}
		res, err := s.BackfillCost(ctx)
		if err != nil || res != (CostBackfill{}) {
			t.Errorf("second BackfillCost = %+v, %v; want nothing", res, err)
		}
	})

	t.Run("OB-14_a_price_added_later_fills_the_rows_that_had_none", func(t *testing.T) {
		tab := model.CostTable{}
		s, _ := costRig(t, &tab)
		rawRow(t, s, 1, "claude-opus-5-5", "pick", "pick", nov, 1_000_000)
		if _, err := s.BackfillCost(ctx); err != nil {
			t.Fatalf("BackfillCost: %v", err)
		}
		if got := totals(t, s)[0].USDEq; got != nil {
			t.Fatalf("USDEq without a price = %v, want nil", *got)
		}
		tab = costTable()
		res, err := s.BackfillCost(ctx)
		if err != nil || res != (CostBackfill{Priced: 1}) {
			t.Fatalf("BackfillCost = %+v, %v; want one row priced", res, err)
		}
		if got := totals(t, s)[0].USDEq; got == nil || *got != 4 {
			t.Errorf("USDEq = %v, want 4", got)
		}
	})
}
