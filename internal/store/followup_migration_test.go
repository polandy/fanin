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

const followUpMigration = "0059_follow_up_owner_task.sql"

// TestFollowUpOwnerTaskMigration covers SCENARIOS OC-45 for a store that queued follow-ups before the fix: they
// become owner tasks, any other task keeps its flag.
func TestFollowUpOwnerTaskMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFS, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= followUpMigration {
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
	parent := model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}
	follow := model.TaskID("t2")
	insertPreRankTask(t, old, string(parent.ID), parent.Project, "", false, t0)
	insertPreRankTask(t, old, string(follow), parent.Project, "Raised by the review of PR #7 ...", false, t0)
	if _, err := old.db.ExecContext(ctx, `UPDATE tasks SET title = 'follow-up: B2' WHERE id = ?`, string(follow)); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	closeOnCleanup(t, s)
	for _, tc := range []struct {
		id    model.TaskID
		owner bool
	}{{follow, true}, {parent.ID, false}} {
		got, err := s.Task(ctx, tc.id)
		if err != nil || got.OwnerTask != tc.owner {
			t.Errorf("task %s OwnerTask = %v (%v), want %v", tc.id, got.OwnerTask, err, tc.owner)
		}
	}
}
