package store

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// legacyMigrations is the schema before the budget checks replaced the per-report token_usage event.
func legacyMigrations(t *testing.T) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFS, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= "0035" {
			continue
		}
		body, err := fs.ReadFile(migrationFS, migrationDir+"/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		out[migrationDir+"/"+e.Name()] = &fstest.MapFile{Data: body}
	}
	return out
}

// UI-R09: a usage report moves the run's running total and appends no event; the scheduler's check is pending instead.
func TestUIR09BudgetReportAppendsNoEvent(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1})
	})
	for _, total := range []int64{100, 250, 400} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetRunBudget(ctx, "r1", model.Budget{TotalTokens: total})
		})
	}
	run, err := s.Run(ctx, "r1")
	if err != nil || run.Budget.TotalTokens != 400 {
		t.Fatalf("Run = %+v, %v; want the running total 400", run.Budget, err)
	}
	for _, typ := range eventTypes(t, s, "t1") {
		if typ == model.EventTokenUsage {
			t.Errorf("a token_usage event was appended; the total lives on the run")
		}
	}
	checks, err := s.BudgetChecks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []BudgetCheck{{Project: checks[0].Project, TaskID: "t1", RunID: "r1", Rev: 3}}
	if len(checks) != 1 || cmp.Diff(want, checks) != "" {
		t.Fatalf("BudgetChecks = %+v, want one pending check of r1 at revision 3", checks)
	}
	// A newer report keeps the check; only the one that was seen is cleared.
	stale := checks[0]
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetRunBudget(ctx, "r1", model.Budget{TotalTokens: 500})
	})
	if err := s.ClearBudgetCheck(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.BudgetChecks(ctx); len(got) != 1 || got[0].Rev != 4 {
		t.Fatalf("BudgetChecks after clearing a stale one = %+v, want the check at revision 4", got)
	}
	if err := s.ClearBudgetCheck(ctx, BudgetCheck{RunID: "r1", Rev: 4}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.BudgetChecks(ctx); len(got) != 0 {
		t.Fatalf("BudgetChecks = %+v, want none", got)
	}
}

// UI-R09: the migration drops the per-report token_usage events of runs, keeps the headless ones and the totals.
func TestUIR09MigrationDropsRunUsageEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fanin.db")
	ctx := context.Background()
	old, err := open(ctx, path, clock.NewManual(t0), legacyMigrations(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO events (type, project, task_id, run_id, at, detail) VALUES
			('token_usage', 'alpha', 't1', 'r1', 1, '100 tokens'),
			('token_usage', 'alpha', 't1', 'r1', 2, '250 tokens'),
			('token_usage', 'alpha', 't1', '', 3, 'pick: 7 tokens (input 4, output 3, cache creation 0, cache read 0)'),
			('task_created', 'alpha', 't1', '', 4, 'x')`,
		`INSERT INTO tasks (id, project, title, prompt, shape, state, owner_task, after_ids, owner_model, project_model,
			picked_model, created_at, updated_at) VALUES ('t1', 'alpha', 'x', '', 'pr', 'running', 0, '', '', '', '', 1, 1)`,
		`INSERT INTO runs (id, task_id, number, slot, branch, token, fix_rounds, review_nudges, stalls, input_tokens,
			output_tokens, total_tokens, state, result, started_at, ended_at)
			VALUES ('r1', 't1', 1, 0, '', '', 0, 0, 0, 0, 0, 250, 'working', '', 1, 0)`,
	} {
		if _, err := old.db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed: %v\n%s", err, q)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, path, clock.NewManual(t0))
	var details []string
	rows, err := s.db.QueryContext(ctx, `SELECT detail FROM events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		details = append(details, d)
	}
	_ = rows.Close()
	// The headless call's event stays through 0035; 0039 then moves it to telemetry (SQ-17).
	want := []string{"x"}
	if d := cmp.Diff(want, details); d != "" {
		t.Errorf("events after the migration (-want +got):\n%s", d)
	}
	run, err := s.Run(ctx, "r1")
	if err != nil || run.Budget.TotalTokens != 250 {
		t.Errorf("Run = %+v, %v; want the total 250 kept", run.Budget, err)
	}
}
