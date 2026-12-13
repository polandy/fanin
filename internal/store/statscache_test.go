package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// seedStatsCache stores one row of every table StatsData reads at each of the minutes, raw, before any read.
func seedStatsCache(t *testing.T, s *Store, minutes ...int) {
	t.Helper()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for i, m := range minutes {
		at := toDB(t0.Add(time.Duration(m) * time.Minute))
		id := fmt.Sprintf("t%d", i)
		exec(`INSERT INTO task_facts (task_id, project, created_at, first_started_at, first_gating_at, finished_at,
			outcome, runs, nudges, reviews, first_review, real_questions, artefact_questions, owner_wait_seconds,
			red_gates, billable_tokens, nudge_tokens, usd_eq, zero_touch, legacy, facts_version)
			VALUES (?, 'p', 0, 0, 0, ?, 'merged', 1, '{}', 0, '', 0, 0, 0, 0, 0, 0, NULL, 1, 0, 3)`, id, at)
		exec(`INSERT INTO token_usage (project, task_id, run_id, shape, model, phase, label, input_tokens,
			cache_creation_tokens, cache_read_tokens, output_tokens, missing, at, usd_eq)
			VALUES ('p', ?, 'r1', 'pr', ?, 'implementation', ?, 100, 0, 0, 10, 0, ?, NULL)`, id, usageModelB, id, at)
		exec(`INSERT INTO ci_runs (project, task_id, pr, head, check_name, conclusion, reason, branch, started_at,
			finished_at, duration_ns) VALUES ('p', ?, 1, ?, 'ci', 'failure', '', ?, 0, ?, 0)`,
			id, id, string(model.CIBranchPR), at)
		awEvent(t, s, model.EventOwnerIntervened, id, m, "", "", `{"kind":"`+model.InterventionHoldAdd+`"}`)
		awEvent(t, s, model.EventQuestionAsked, id, m, "", "", `{"arbiter":"true"}`)
		awEvent(t, s, model.EventQuestionAnswered, id, m, "", "", `{"arbiter_agreed":"true"}`)
		awEvent(t, s, model.EventQuestionAsked, id, m, "", "", `not json`)
		hour := toDB(t0.Add(time.Duration(m) * time.Minute).Truncate(time.Hour))
		exec(`INSERT OR REPLACE INTO slot_hourly (hour, host, busy_seconds, available_seconds, unreachable_seconds)
			VALUES (?, 'nuc', 60, 3600, 0)`, hour)
		exec(`INSERT OR REPLACE INTO slot_class_hourly (hour, project, class, busy_seconds) VALUES (?, 'p', 'pr', 60)`, hour)
	}
}

// TestStatsCacheEqualsUncachedSF43: see SCENARIOS SF-43. Every window inside the cached one answers exactly what the
// uncached read answers, from one base read while nothing is written.
func TestStatsCacheEqualsUncachedSF43(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	seedStatsCache(t, s, -3000, -120, -61, -60, -59, 0, 1, 59, 60, 61, 600, 3000)
	wide := [2]time.Time{t0.Add(-30 * model.Day), t0.Add(2 * time.Hour)}
	windows := [][2]time.Time{
		wide,
		{t0.Add(-time.Hour), t0},
		{t0.Add(-time.Hour), t0.Add(time.Hour)},
		{t0.Add(-59 * time.Minute), t0.Add(59*time.Minute + time.Second)},
		{t0.Add(time.Minute), t0.Add(time.Minute)},
		{t0.Add(30 * time.Minute), t0.Add(30 * model.Day)},
	}
	for _, w := range windows {
		got, err := s.StatsData(ctx, w[0], w[1])
		if err != nil {
			t.Fatal(err)
		}
		want, err := s.statsDataUncached(ctx, w[0], w[1])
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("cached read of (%s, %s] (-uncached +cached):\n%s", w[0], w[1], diff)
		}
	}
	if n := s.statsLoads.Load(); n != 1 {
		t.Errorf("base reads = %d for %d windows inside the first one; want 1", n, len(windows))
	}
	wider := t0.Add(-31 * model.Day)
	got, err := s.StatsData(ctx, wider, t0)
	if err != nil {
		t.Fatal(err)
	}
	want, err := s.statsDataUncached(ctx, wider, t0)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("wider read (-uncached +cached):\n%s", diff)
	}
	if n := s.statsLoads.Load(); n != 2 {
		t.Errorf("base reads = %d after a window that starts earlier; want 2", n)
	}
}

// TestStatsCacheInvalidatedOnWriteSF43: see SCENARIOS SF-43. A committed write drops the cached base: the next read
// sees the new event and reads the base once more.
func TestStatsCacheInvalidatedOnWriteSF43(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	from, to := t0.Add(-time.Hour), t0.Add(time.Hour)
	before, err := s.StatsData(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Interventions) != 0 {
		t.Fatalf("interventions before the write = %+v; want none", before.Interventions)
	}
	clk.Advance(time.Minute)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerIntervened, Project: project, TaskID: "t1",
			Attrs: model.Attrs{model.AttrKind: model.InterventionHoldAdd}})
		return err
	})
	after, err := s.StatsData(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.InterventionRow{{TaskID: "t1", Project: project, Kind: model.InterventionHoldAdd,
		At: t0.Add(time.Minute)}}
	if diff := cmp.Diff(want, after.Interventions); diff != "" {
		t.Errorf("interventions after the write (-want +got):\n%s", diff)
	}
	if n := s.statsLoads.Load(); n != 2 {
		t.Errorf("base reads = %d; want 2, one per write generation", n)
	}
	if _, err := s.StatsData(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	if n := s.statsLoads.Load(); n != 2 {
		t.Errorf("base reads = %d after a read without a write in between; want still 2", n)
	}
}

// TestStatsCacheFailedReadNotKeptSF43: see SCENARIOS SF-43. A base read that fails is an error and is not cached.
func TestStatsCacheFailedReadNotKeptSF43(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE ci_runs RENAME TO ci_runs_away`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StatsData(ctx, t0, t0.Add(time.Hour)); err == nil {
		t.Fatal("read without ci_runs = nil; want an error")
	}
	if _, err := s.exec(ctx, "test", `ALTER TABLE ci_runs_away RENAME TO ci_runs`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StatsData(ctx, t0, t0.Add(time.Hour)); err != nil {
		t.Errorf("read after the table is back = %v; want the base read again", err)
	}
}

// TestStatsArbiterReadUsesTypeIndexSF43: see SCENARIOS SF-43. The arbiter rows are read through the events type
// index, never by scanning the whole event log.
func TestStatsArbiterReadUsesTypeIndexSF43(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	rows, err := s.db.QueryContext(ctx, `EXPLAIN QUERY PLAN `+statsArbiterSQL, string(model.EventQuestionAsked),
		string(model.EventQuestionAnswered), int64(0), int64(1), string(model.EventQuestionAsked), model.AttrTrue,
		string(model.EventQuestionAnswered))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scanAll(rows, func(sc scanner) (string, error) {
		var id, parent, unused int
		var detail string
		err := sc.Scan(&id, &parent, &unused, &detail)
		return detail, err
	})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(plan, "\n")
	if !strings.Contains(text, "USING INDEX events_type") || strings.Contains(text, "SCAN events") {
		t.Errorf("arbiter read plan:\n%s\nwant a search through events_type, no scan of events", text)
	}
}
