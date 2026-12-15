package store

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const gatePRMigration = "0092_gating_pr.sql"

// TestGatingPRMigration covers SCENARIOS GH-81: an open gating task without a PR gets the newest PR its
// gate_started events name; a task that already has one, and a queued task, keep theirs.
func TestGatingPRMigration(t *testing.T) {
	t.Run("GH-81_backfill_from_gate_started", gatingPRMigration)
}

func gatingPRMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFS, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= gatePRMigration {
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
	for _, id := range []string{"g1", "g2", "q1"} {
		insertPreRankTask(t, old, id, cursorAlpha, "", false, t0)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := old.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE tasks SET state = 'gating' WHERE id IN ('g1', 'g2')`)
	exec(`UPDATE tasks SET pr = 9 WHERE id = 'g2'`)
	for _, ev := range []struct{ task, detail string }{
		{"g1", "#11 at abc"}, {"g1", "#12 at def"}, {"g2", "#13"}, {"q1", "#14"},
	} {
		exec(`INSERT INTO events (type, project, task_id, run_id, at, detail) VALUES ('gate_started', ?, ?, '', 0, ?)`,
			cursorAlpha, ev.task, ev.detail)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	closeOnCleanup(t, s)
	for id, want := range map[model.TaskID]int{"g1": 12, "g2": 9, "q1": 0} {
		got, err := s.Task(ctx, id)
		if err != nil || got.PR != want {
			t.Errorf("task %s PR = %d (%v), want %d", id, got.PR, err, want)
		}
	}
}
