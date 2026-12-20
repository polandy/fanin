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

// tokenSums adds up what the cost and token measures read from ledger rows.
type tokenSums struct {
	billable, unpriced int64
	count              model.TokenCount
	usd                float64
}

func sumTokens(rows []model.TokenRow) tokenSums {
	var s tokenSums
	for _, r := range rows {
		s.billable += r.Billable
		s.count = s.count.Add(r.Count)
		if r.USD == nil {
			s.unpriced += r.Billable
		} else {
			s.usd += *r.USD
		}
	}
	return s
}

// TestRolledTokensEqualRowsSF54: see SCENARIOS SF-54. Tokens older than model.RawLedgerSpan come from the rollup,
// and their sums (tokens by kind, billable, unpriced, USD to the micro-dollar) equal a read of the ledger rows, before
// and after the hours are compacted into days.
func TestRolledTokensEqualRowsSF54(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for i, r := range []struct {
		at      time.Duration
		project string
		usd     any
	}{
		{0, "p", 0.123456789}, {time.Hour, "p", 0.5}, {2 * model.Day, "q", nil}, {2*model.Day + time.Minute, "q", 0.25},
	} {
		exec(`INSERT INTO token_usage (project, task_id, run_id, shape, model, phase, label, input_tokens,
			cache_creation_tokens, cache_read_tokens, output_tokens, missing, at, usd_eq)
			VALUES (?, 't', 'r', 'pr', 'm', 'implementation', ?, 100, 20, 3000, 10, 0, ?, ?)`, r.project,
			"l"+string(rune('a'+i)), toDB(t0.Add(r.at)), r.usd)
	}
	from := t0.Add(-2 * model.Day)
	check := func(stage string) {
		t.Helper()
		to := clk.Now()
		got, err := s.StatsData(ctx, from, to)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := s.statsDataBetween(ctx, toDB(from), toDB(to), toDB(from), math.MinInt64)
		if err != nil {
			t.Fatal(err)
		}
		g, w := sumTokens(got.Tokens), sumTokens(raw.Tokens)
		if g.billable != w.billable || g.unpriced != w.unpriced || g.count != w.count || math.Abs(g.usd-w.usd) > 1e-6 {
			t.Errorf("%s: rolled sums %+v; want the rows' %+v", stage, g, w)
		}
		for _, r := range got.Tokens {
			if r.TaskID != "" {
				t.Errorf("%s: row %+v read raw; want every row older than %v rolled up", stage, r, model.RawLedgerSpan)
			}
		}
		if !got.DataFrom.Equal(t0.Truncate(model.Day)) {
			t.Errorf("%s: data_from = %v; want the first ledger day %v", stage, got.DataFrom, t0.Truncate(model.Day))
		}
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	clk.Advance(40 * model.Day)
	check("hourly")
	clk.Advance(80 * model.Day)
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	if n := total(daily(t, s), model.MetricTokensKind); n != 4*3130 {
		t.Fatalf("daily tokens_kind = %d; want the compacted %d", n, 4*3130)
	}
	check("daily")
}

// tokenMetrics keeps the rows of the token rollup metrics of SF-54.
func tokenMetrics(rows []model.RollupRow) []model.RollupRow {
	var out []model.RollupRow
	for _, r := range rows {
		switch r.Metric {
		case model.MetricTokensKind, model.MetricTokensUnpriced, model.MetricUSDEq:
			out = append(out, r)
		}
	}
	return out
}

// TestTokenKindsMigrationBackfillsSF54: see SCENARIOS SF-54. Migration 0108 writes the token rollup metrics of the
// ledger rows already there, the same rows a rebuild writes.
func TestTokenKindsMigrationBackfillsSF54(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, "0108_stats_token_kinds.sql"))
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	for i, usd := range []any{nil, 0.5, 0.1234567} {
		if _, err := old.db.ExecContext(ctx, `INSERT INTO token_usage (project, task_id, run_id, shape, model, phase,
			label, input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens, missing, at, usd_eq)
			VALUES (?, '', '', 'pr', 'opus', 'pick', ?, 10, 0, 2, 3, 0, ?, ?)`, project, "l"+string(rune('a'+i)),
			toDB(t0.Add(time.Duration(i)*time.Hour)), usd); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := open(ctx, path, clock.NewManual(t0.Add(3*time.Hour)), migrationFS)
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	migrated := tokenMetrics(hourly(t, s))
	if len(migrated) == 0 {
		t.Fatal("the migration wrote no token rollup rows")
	}
	if _, err := s.RebuildStats(ctx); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(tokenMetrics(hourly(t, s)), migrated); d != "" {
		t.Errorf("migrated rows differ from a rebuild (-rebuild +migrated):\n%s", d)
	}
}
