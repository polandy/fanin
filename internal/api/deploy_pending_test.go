package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS DP-16, UI-R59: a pending merged task carries its title, live or archived; a missing one an empty title.
func TestDP16SnapshotPendingTitle(t *testing.T) {
	stateDir := t.TempDir()
	e := newEnvConfig(t, func(cfg *Config) { cfg.StateDir = stateDir })
	ctx := context.Background()
	const archived, archivedTitle, live = "old", "feat: archived title", "live"
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: archived, Project: projAlpha, Title: archivedTitle, Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
			if err := tx.SetTaskState(ctx, archived, st, ""); err != nil {
				return err
			}
		}
		return nil
	})
	if _, err := e.st.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(model.DefaultArchiveAfter + model.Day)
	got, err := e.st.ArchiveTasks(ctx, store.ArchiveBatch{Before: e.clk.Now().Add(-model.DefaultArchiveAfter),
		Limit: 1, Files: archive.Dir{Path: t.TempDir()}})
	if err != nil || got.Tasks != 1 {
		t.Fatalf("ArchiveTasks = %+v, %v; want the task archived", got, err)
	}
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: live, Project: projAlpha, Title: "feat: live title", Shape: model.ShapePR})
	})
	for _, id := range []string{live, archived, missingTask} {
		if err := deploy.MarkMerged(stateDir, "abc1234", id); err != nil {
			t.Fatal(err)
		}
	}
	var snap wire.Snapshot
	e.get(t, "/api/v1/snapshot", &snap, nil)
	titles := map[string]string{}
	for _, p := range snap.Deploy.Pending {
		titles[p.Task] = p.Title
	}
	want := map[string]string{live: "feat: live title", archived: archivedTitle, missingTask: ""}
	if diff := cmp.Diff(want, titles); diff != "" {
		t.Errorf("pending titles (-want +got):\n%s", diff)
	}
}

type brokenTaskRef struct{ Source }

func (brokenTaskRef) TaskRef(context.Context, model.TaskID) (model.Task, error) {
	return model.Task{}, errBrokenTaskRef
}

var errBrokenTaskRef = errors.New("database is locked")

// see SCENARIOS DP-16: a task that cannot be read fails the snapshot, never an empty title.
func TestDP16PendingTitleReadError(t *testing.T) {
	stateDir := t.TempDir()
	e := newEnvConfig(t, func(cfg *Config) { cfg.StateDir = stateDir; cfg.Source = brokenTaskRef{cfg.Source} })
	if err := deploy.MarkMerged(stateDir, "abc1234", missingTask); err != nil {
		t.Fatal(err)
	}
	if r := e.get(t, "/api/v1/snapshot", nil, nil); r.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500: %s", r.StatusCode, r.Body)
	}
}
