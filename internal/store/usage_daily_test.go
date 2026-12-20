package store

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const usageReviewLabel = "review"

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

// see SCENARIOS SQ-47.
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
		Label: usageReviewLabel, TokenCount: model.TokenCount{Input: 3, CacheRead: 40, Output: 2}}

	t.Run("SQ-47_totals_equal_the_full_scan_across_days_and_a_row_that_grows_over_midnight", func(t *testing.T) {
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

	t.Run("SQ-47_a_deleted_or_rewritten_ledger_row_moves_the_rollup_with_it", func(t *testing.T) {
		s := usageRig(t)
		book(t, s, worker, head)
		if _, err := s.db.ExecContext(ctx, `UPDATE token_usage SET model = 'sonnet', usd_eq = 1.5 WHERE label = ?`, usageReviewLabel); err != nil {
			t.Fatal(err)
		}
		assertRollupEqualsScan(t, s)
		if _, err := s.db.ExecContext(ctx, `DELETE FROM token_usage WHERE label = ?`, usageReviewLabel); err != nil {
			t.Fatal(err)
		}
		assertRollupEqualsScan(t, s)
	})

	t.Run("SQ-47_a_rollup_write_error_fails_the_ledger_write_and_books_nothing", func(t *testing.T) {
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

// see SCENARIOS SQ-47: migration 0106 backfills the rollup from the ledger rows already there.
func TestTokenUsageDailyMigrationBackfills(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, "0106_token_usage_daily.sql"))
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	day := t0.Add(-48 * time.Hour)
	for i, usd := range []any{nil, 0.5, 0.25} {
		if _, err := old.db.ExecContext(ctx, `INSERT INTO token_usage (project, task_id, run_id, shape, model, phase,
			label, input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens, missing, at, usd_eq)
			VALUES (?, '', '', 'pr', 'opus', 'pick', ?, 10, 1, 2, 3, 0, ?, ?)`, project, "l"+string(rune('a'+i)),
			toDB(day.Add(time.Duration(i)*24*time.Hour)), usd); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	assertRollupEqualsScan(t, s)
	got := totals(t, s)
	if len(got) != 1 || got[0].Calls != 3 || got[0].USDEq != nil {
		t.Fatalf("totals = %+v, want one group of 3 calls and no usd_eq (one row is unpriced)", got)
	}
}
