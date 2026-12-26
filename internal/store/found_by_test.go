package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
)

const foundByMigration = "0127_task_found_by.sql"

// see SCENARIOS SF-100, SF-103 to SF-106: found_by is stored with the task, a review follow-up carries
// review_follow_up and the stats read the escapes by creation.
func TestFoundBySF100(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-100_the_task_row_keeps_found_by", func(t *testing.T) {
		s, _ := newStore(t)
		in := task("t1")
		in.FoundBy = model.FoundByAcceptance
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, in) })
		got, err := s.Task(ctx, "t1")
		if err != nil || got.FoundBy != model.FoundByAcceptance || got.Revision != model.FirstRevision {
			t.Errorf("Task = %+v, %v; want found_by %s at the first revision", got, err, model.FoundByAcceptance)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t2")) })
		if got, err := s.Task(ctx, "t2"); err != nil || got.FoundBy != "" {
			t.Errorf("Task t2 = %+v, %v; want no found_by", got, err)
		}
	})
	t.Run("SF-103_a_follow_up_from_a_review_blocker_carries_review_follow_up", func(t *testing.T) {
		s, _ := newStore(t)
		parent := model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}
		out := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{impactBlocker("B2", model.ImpactWrongBehaviour)})
		var ids []model.TaskID
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			got, err := tx.SaveBlockers(ctx, parent, 7, out.Ledger, out.FollowUps, out.Progress)
			ids = got.Queued
			return err
		})
		if len(ids) != 1 {
			t.Fatalf("follow-up tasks = %v, want 1", ids)
		}
		got, err := s.Task(ctx, ids[0])
		if err != nil || got.FoundBy != model.FoundByReviewFollowUp {
			t.Errorf("Task = %+v, %v; want found_by %s", got, err, model.FoundByReviewFollowUp)
		}
		if p, err := s.Task(ctx, parent.ID); err != nil || p.FoundBy != "" {
			t.Errorf("parent = %+v, %v; want no found_by", p, err)
		}
	})
	t.Run("SF-104_the_stats_read_the_escapes_created_in_the_window", func(t *testing.T) {
		s, clk := newStore(t)
		from := clk.Now()
		for _, tc := range []struct {
			id string
			by model.FoundBy
		}{{"t1", model.FoundByCIMain}, {"t2", ""}, {"t3", model.FoundByOwner}} {
			clk.Advance(time.Minute)
			in := task(tc.id)
			in.FoundBy = tc.by
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, in) })
		}
		d, err := s.StatsData(ctx, from, clk.Now())
		if err != nil {
			t.Fatalf("StatsData: %v", err)
		}
		want := []model.EscapeRow{
			{TaskID: "t1", Project: project, FoundBy: model.FoundByCIMain, At: from.Add(time.Minute)},
			{TaskID: "t3", Project: project, FoundBy: model.FoundByOwner, At: from.Add(3 * time.Minute)},
		}
		if diff := cmp.Diff(want, d.Escapes); diff != "" {
			t.Errorf("escapes (-want +got):\n%s", diff)
		}
		if !d.EscapesFrom.IsZero() {
			t.Errorf("escapes from = %v on a store that started with the column, want zero", d.EscapesFrom)
		}
		later, err := s.StatsData(ctx, from.Add(time.Minute), clk.Now())
		if err != nil || len(later.Escapes) != 1 || later.Escapes[0].TaskID != "t3" {
			t.Errorf("escapes after t1 = %+v, %v; want t3 only", later.Escapes, err)
		}
	})
	t.Run("SF-104_the_migration_starts_coverage_after_the_newest_older_task", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, foundByMigration))
		if err != nil {
			t.Fatalf("open before the migration: %v", err)
		}
		newest := t0.Add(-time.Hour)
		insertPreRankTask(t, old, "t1", cursorAlpha, "", false, t0.Add(-2*time.Hour))
		insertPreRankTask(t, old, "t2", cursorAlpha, "", false, newest)
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
		if err != nil {
			t.Fatalf("open with the migration: %v", err)
		}
		closeOnCleanup(t, s)
		d, err := s.StatsData(ctx, t0.Add(-3*time.Hour), t0)
		if err != nil || !d.EscapesFrom.Equal(newest) {
			t.Errorf("escapes from = %v, %v; want the newest older task %v", d.EscapesFrom, err, newest)
		}
		if len(d.Escapes) != 0 {
			t.Errorf("escapes = %+v; want none from tasks older than the column", d.Escapes)
		}
	})
	t.Run("SF-104_covered_from_is_the_instant_the_column_started", func(t *testing.T) {
		s, clk := newStore(t)
		start := clk.Now().Add(-time.Hour)
		if _, err := s.db.ExecContext(ctx, `UPDATE stats_state SET found_by_from = ?`, toDB(start)); err != nil {
			t.Fatal(err)
		}
		d, err := s.StatsData(ctx, clk.Now().Add(-2*time.Hour), clk.Now())
		if err != nil || !d.EscapesFrom.Equal(start) {
			t.Errorf("escapes from = %v, %v; want %v", d.EscapesFrom, err, start)
		}
	})
	t.Run("SF-101_a_stored_unknown_value_is_corrupt_not_empty", func(t *testing.T) {
		s, clk := newStore(t)
		from := clk.Now()
		clk.Advance(time.Minute)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET found_by = 'qa'`); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Task(ctx, "t1"); err == nil {
			t.Errorf("Task = %+v, nil; want a corrupt row error", got)
		}
		if d, err := s.StatsData(ctx, from, clk.Now()); err == nil {
			t.Errorf("StatsData = %+v, nil; want a corrupt row error", d.Escapes)
		}
	})
	t.Run("SF-106_an_unreadable_tasks_table_is_an_error_of_the_stats_read", func(t *testing.T) {
		s, clk := newStore(t)
		if _, err := s.db.ExecContext(ctx, `ALTER TABLE tasks RENAME TO tasks_gone`); err != nil {
			t.Fatalf("rename tasks: %v", err)
		}
		if d, err := s.StatsData(ctx, clk.Now().Add(-time.Hour), clk.Now()); err == nil {
			t.Errorf("StatsData without tasks = %+v, nil; want an error", d.Escapes)
		}
	})
}
