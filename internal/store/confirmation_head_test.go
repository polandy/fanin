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

const (
	confirmationHeadMigration = "0128_confirmation_head.sql"
	staleGo                   = "cf-1"
)

// see SCENARIOS OA-109
func TestOA109OpenGoWithoutAHeadEndsAsStale(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFS, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= confirmationHeadMigration {
			continue
		}
		data, err := fs.ReadFile(migrationFS, migrationDir+"/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		before[migrationDir+"/"+e.Name()] = &fstest.MapFile{Data: data}
	}
	old, err := open(ctx, path, clock.NewManual(t0), before)
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	insertPreRankTask(t, old, "t1", cursorAlpha, "", false, t0)
	if _, err := old.db.ExecContext(ctx, `INSERT INTO task_loop (task_id, updated_at, go_seq, verdict_attrs) VALUES ('t1', 0, 5, '')
		ON CONFLICT (task_id) DO UPDATE SET go_seq = 5`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.ExecContext(ctx, `INSERT OR IGNORE INTO event_types (name) VALUES ('task_state')`); err != nil {
		t.Fatal(err)
	}
	left := map[model.TaskState]int64{}
	for _, to := range []model.TaskState{model.TaskGating, model.TaskQueued, model.TaskGating} {
		if err := old.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			seq, err := tx.AppendEvent(ctx, model.Event{Type: model.EventNotified, Project: cursorAlpha, TaskID: "t1"})
			if err != nil {
				return err
			}
			left[to] = seq
			_, err = tx.tx.ExecContext(ctx, `UPDATE events SET to_state = ?,
				type_id = (SELECT id FROM event_types WHERE name = 'task_state') WHERE seq = ?`, string(to), seq)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	far := toDB(t0.Add(model.ConfirmationTTL))
	for _, row := range []struct{ action, status string }{
		{string(model.ConfirmGo), string(model.ConfirmPending)}, {string(model.ConfirmCancel), string(model.ConfirmPending)},
		{string(model.ConfirmGo), string(model.ConfirmApproved)},
	} {
		if _, err := old.db.ExecContext(ctx, `INSERT INTO confirmations (action, task_id, requested_at, expires_at, status,
			reason, replacement, cascade) VALUES (?, 't1', ?, ?, ?, '', '', 0)`, row.action, toDB(t0), far, row.status); err != nil {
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
	closeOnCleanup(t, s)
	got := map[string]model.ConfirmStatus{}
	for _, id := range []string{staleGo, "cf-2", "cf-3"} {
		var c model.Confirmation
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			c, err = tx.Confirmation(ctx, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		got[id] = c.Status
		if id == staleGo && c.ClosedReason == "" {
			t.Errorf("%s closed without a reason", id)
		}
	}
	if f := decisionFacts(t, s, "t1"); f.GoSeq != 5 || f.GoCovers {
		t.Errorf("MG-51 facts = go %d covers %v, want the old go kept and covering nothing", f.GoSeq, f.GoCovers)
	}
	var leftSeq int64
	if err := s.db.QueryRowContext(ctx, `SELECT left_gating_seq FROM task_loop WHERE task_id = 't1'`).Scan(&leftSeq); err != nil {
		t.Fatal(err)
	}
	if leftSeq == 0 || leftSeq != left[model.TaskQueued] {
		t.Errorf("MG-55 left_gating_seq = %d, want %d: the last state out of gating", leftSeq, left[model.TaskQueued])
	}
	want := map[string]model.ConfirmStatus{staleGo: model.ConfirmDenied, "cf-2": model.ConfirmPending, "cf-3": model.ConfirmApproved}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("statuses after the migration (-want +got):\n%s", d)
	}
}
