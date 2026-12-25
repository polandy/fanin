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
	confirmationHeadMigration = "0130_confirmation_head.sql"
	staleGo                   = "cf-1"
)

// see SCENARIOS OA-108
func TestOA108OpenGoWithoutAHeadEndsAsStale(t *testing.T) {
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
	want := map[string]model.ConfirmStatus{staleGo: model.ConfirmDenied, "cf-2": model.ConfirmPending, "cf-3": model.ConfirmApproved}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("statuses after the migration (-want +got):\n%s", d)
	}
}
