package store

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// fullScanTotals is the sum the snapshot made before the daily rollup: every ledger row, grouped.
func fullScanTotals(t *testing.T, s *Store) []model.TokenTotal {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(), `SELECT project, shape, model, phase, `+totalsSQL+`
		FROM token_usage GROUP BY project, shape, model, phase ORDER BY project, shape, model, phase`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := scanAll(rows, func(sc scanner) (model.TokenTotal, error) {
		var g model.TokenTotal
		var shape, phase string
		err := sc.Scan(append([]any{&g.Project, &shape, &g.Model, &phase}, totalsDest(&g)...)...)
		g.Shape, g.Phase = model.Shape(shape), model.Phase(phase)
		return g, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func assertRollupEqualsScan(t *testing.T, s *Store) {
	t.Helper()
	want := fullScanTotals(t, s)
	if len(want) == 0 {
		t.Fatal("the fixture booked nothing")
	}
	if diff := cmp.Diff(want, totals(t, s), cmp.Comparer(func(a, b float64) bool { return math.Abs(a-b) < 1e-9 })); diff != "" {
		t.Fatalf("TokenTotals differs from the full ledger scan (-scan +rollup):\n%s", diff)
	}
}

func rollupRig(t *testing.T) (*Store, *clock.Manual) {
	t.Helper()
	s, clk := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task(usageTask)); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: usageTask, Number: 1})
	})
	return s, clk
}

// see SCENARIOS SQ-45.
func TestTokenTotalsDailyRollup(t *testing.T) {
	ctx := context.Background()
	book := func(t *testing.T, s *Store, us ...model.TokenUsage) {
		t.Helper()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, u := range us {
				if err := tx.AddTokenUsage(ctx, u); err != nil {
					return err
				}
			}
			return nil
		})
	}
	worker := model.TokenUsage{Project: project, TaskID: usageTask, RunID: "r1", Model: usageModelA,
		Phase: model.PhaseImplementation, Label: "implementation", ModelCalls: 1,
		TokenCount: model.TokenCount{Input: 10, Output: 5}}
	head := model.TokenUsage{Project: project, TaskID: usageTask, Model: usageModelB, Phase: model.PhaseReview,
		Label: "review", TokenCount: model.TokenCount{Input: 3, CacheRead: 40, Output: 2}}

	t.Run("SQ-45_totals_equal_the_full_scan_across_days_and_a_row_that_grows_over_midnight", func(t *testing.T) {
		s, clk := rollupRig(t)
		book(t, s, worker, head)
		assertRollupEqualsScan(t, s)
		for range 3 {
			clk.Advance(24 * time.Hour)
			book(t, s, worker, head, model.TokenUsage{Project: project, TaskID: usageTask, RunID: "r1", Model: usageModelA,
				Phase: model.PhaseImplementation, Label: "implementation", Subagent: true, Missing: 1,
				TokenCount: model.TokenCount{Output: 7}})
			assertRollupEqualsScan(t, s)
		}
		// a day boundary: a second before and after midnight UTC
		clk.Advance(clk.Now().Truncate(24 * time.Hour).Add(24*time.Hour - time.Second).Sub(clk.Now()))
		book(t, s, worker)
		clk.Advance(2 * time.Second)
		book(t, s, worker, head)
		assertRollupEqualsScan(t, s)
	})

	t.Run("SQ-45_a_deleted_or_rewritten_ledger_row_moves_the_rollup_with_it", func(t *testing.T) {
		s := usageRig(t)
		book(t, s, worker, head)
		if _, err := s.db.ExecContext(ctx, `UPDATE token_usage SET model = 'sonnet', usd_eq = 1.5 WHERE phase = 'review'`); err != nil {
			t.Fatal(err)
		}
		assertRollupEqualsScan(t, s)
		if _, err := s.db.ExecContext(ctx, `DELETE FROM token_usage WHERE phase = 'review'`); err != nil {
			t.Fatal(err)
		}
		assertRollupEqualsScan(t, s)
	})

	t.Run("SQ-45_a_rollup_write_error_fails_the_ledger_write_and_books_nothing", func(t *testing.T) {
		s := usageRig(t)
		book(t, s, worker)
		if _, err := s.db.ExecContext(ctx, `DROP TABLE token_usage_daily`); err != nil {
			t.Fatal(err)
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.AddTokenUsage(ctx, worker) })
		if err == nil {
			t.Fatal("AddTokenUsage with a broken rollup = nil, want the rollup write error")
		}
		var n, calls int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), SUM(model_calls) FROM token_usage`).Scan(&n, &calls); err != nil {
			t.Fatal(err)
		}
		if n != 1 || calls != 1 {
			t.Fatalf("ledger after the failed write = %d rows, %d calls; want the first write only (1, 1)", n, calls)
		}
	})
}
