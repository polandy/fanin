package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// reportedPRMigration is the first migration that keeps the PR a run reported.
const reportedPRMigration = "0131"

// see SCENARIOS MG-41
func TestRunReportedPR(t *testing.T) {
	donePR := func(pr int) model.Result { return model.Result{Kind: model.ResultDonePR, PR: pr} }
	blocked := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which database?"}
	for _, tc := range []struct {
		name string
		set  func(ctx context.Context, tx *Tx) error
		want int
	}{
		{"MG-41_a_later_block_keeps_the_reported_pr", func(ctx context.Context, tx *Tx) error {
			if err := tx.SetRunResult(ctx, "r1", donePR(7)); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, "r1", blocked)
		}, 7},
		{"MG-41_a_newer_done_pr_replaces_it", func(ctx context.Context, tx *Tx) error {
			if err := tx.SetRunResult(ctx, "r1", donePR(7)); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, "r1", donePR(9))
		}, 9},
		{"MG-41_a_block_alone_names_no_pr", func(ctx context.Context, tx *Tx) error {
			return tx.SetRunResult(ctx, "r1", blocked)
		}, 0},
		{"MG-41_a_late_done_pr_is_no_report", func(ctx context.Context, tx *Tx) error {
			return tx.SetLateResult(ctx, "r1", donePR(7))
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Slot: 1})
			})
			mustTx(t, s, tc.set)
			run, err := s.Run(t.Context(), "r1")
			if err != nil {
				t.Fatal(err)
			}
			if run.ReportedPR != tc.want {
				t.Errorf("reported PR = %d, want %d", run.ReportedPR, tc.want)
			}
		})
	}

	t.Run("MG-41_the_migration_takes_the_pr_of_a_stored_done_pr", func(t *testing.T) {
		s, err := open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0),
			migrationsBefore(t, reportedPRMigration))
		if err != nil {
			t.Fatal(err)
		}
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for i, id := range []model.RunID{"r1", "r2", "r3", "r4"} {
				if err := tx.CreateRun(ctx, model.Run{ID: id, TaskID: "t1", Number: i + 1}); err != nil {
					return err
				}
			}
			return nil
		})
		mustExec(t, s.db, `UPDATE runs SET result = CASE id WHEN 'r1' THEN '{"Kind":"done_pr","PR":7}'
			WHEN 'r2' THEN '{"Kind":"blocked","PR":0}' WHEN 'r3' THEN 'not json' ELSE '' END`)
		if s, err = reopen(t, s, migrationFS); err != nil {
			t.Fatal(err)
		}
		got := stringColumn(t, s.db, `SELECT id || '=' || reported_pr FROM runs ORDER BY id`)
		if d := cmp.Diff([]string{"r1=7", "r2=0", "r3=0", "r4=0"}, got); d != "" {
			t.Errorf("reported PRs (-want +got):\n%s", d)
		}
	})
}
