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
	var follow model.TaskID
	if err := old.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, parent); err != nil {
			return err
		}
		ids, err := tx.SaveBlockers(ctx, parent, 7, nil, []model.Blocker{
			blocker("B2", model.BlockerFollowUp, model.BlockerOpen)}, model.BlockerProgress{})
		if err != nil {
			return err
		}
		follow = ids[0]
		_, err = tx.tx.ExecContext(ctx, `UPDATE tasks SET owner_task = 0 WHERE id = ?`, string(follow))
		return err
	}); err != nil {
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
