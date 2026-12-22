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

const hostBackfillMigration = "0112"

// TestRunHostBackfillSF63 covers SCENARIOS SF-63: the migration gives old runs without a host the local host, once.
func TestRunHostBackfillSF63(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, hostBackfillMigration))
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	createTasks(t, old, "t1", "t2")
	mustTx(t, old, func(ctx context.Context, tx *Tx) error {
		for _, r := range []model.Run{{ID: "t1-1", TaskID: "t1", Number: 1, State: model.RunSucceeded},
			{ID: "t2-1", TaskID: "t2", Number: 1, State: model.RunSucceeded, Worker: model.Worker{Host: "far"}}} {
			if err := tx.CreateRun(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	for _, q := range []string{
		`INSERT INTO run_facts (run_id, task_id, project, host, model, started_at, ended_at, state, implementation_tokens,
			fix_tokens, nudge_tokens, billable_tokens, usd_eq, facts_version) VALUES
			('t1-1', 't1', 'alpha', '', '', 1, 2, 'succeeded', 0, 0, 0, 0, NULL, 7)`,
		`INSERT INTO slot_spans (run_id, task_id, project, host, class, started_at, ended_at) VALUES
			('t1-1', 't1', 'alpha', '', 'fresh', 1, 2)`,
	} {
		if _, err := old.db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SF-63_the_migration_fills_old_rows", "SF-63_a_second_open_changes_nothing"} {
		t.Run(name, func(t *testing.T) {
			s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
			if err != nil {
				t.Fatalf("open with the migration: %v", err)
			}
			t.Cleanup(func() {
				if err := s.Close(); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			got := map[string]string{}
			for _, table := range []string{"runs", "run_facts", "slot_spans"} {
				col := "run_id"
				if table == "runs" {
					col = "id"
				}
				rows, err := s.db.QueryContext(ctx, `SELECT `+col+`, host FROM `+table)
				if err != nil {
					t.Fatal(err)
				}
				for rows.Next() {
					var id, host string
					if err := rows.Scan(&id, &host); err != nil {
						t.Fatal(err)
					}
					got[table+"/"+id] = host
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
			}
			want := map[string]string{"runs/t1-1": model.LocalHost, "runs/t2-1": "far",
				"run_facts/t1-1": model.LocalHost, "slot_spans/t1-1": model.LocalHost}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("hosts (-want +got):\n%s", diff)
			}
		})
	}
}

// TestSlotReadFailureSF63 covers SCENARIOS SF-63: a slot read that fails is an error, never a zero.
func TestSlotReadFailureSF63(t *testing.T) {
	s, _ := slotRig(t)
	if _, err := s.db.ExecContext(context.Background(), `DROP TABLE slot_hourly`); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.SlotHourly(context.Background(), time.Time{}, t0.Add(time.Hour)); err == nil {
		t.Errorf("SlotHourly without its table = %v, want an error", rows)
	}
}
