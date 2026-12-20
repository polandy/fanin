package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// archiveEnv is an env whose task read falls back to the archive directory dir.
func archiveEnv(t *testing.T) (*env, archive.Dir) {
	t.Helper()
	dir := archive.Dir{Path: filepath.Join(t.TempDir(), archive.DirName)}
	var st *store.Store
	e := newEnvConfig(t, func(c *Config) {
		c.Archive = func(ctx context.Context, id model.TaskID) (Source, io.Closer, error) {
			v, err := st.ArchivedTask(ctx, id, dir)
			if err != nil {
				return nil, nil, err
			}
			return v.Reader(), v, nil
		}
	})
	st = e.st
	return e, dir
}

// TestArchivedTaskReadOB41: see SCENARIOS OB-41. GET /api/v1/tasks/{id} (and so fanin task show) answers an
// archived task from the archive with the same detail as before; a damaged archive is a 500, never a 404.
func TestArchivedTaskReadOB41(t *testing.T) {
	ctx := context.Background()
	e, dir := archiveEnv(t)
	c := client.New(e.srv.URL, ownerToken, nil)
	id := endTasks(t, e, projAlpha, "a", 1, model.TaskDone)[0]
	if _, err := e.st.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := c.Task(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(model.DefaultArchiveAfter + model.Day)
	got, err := e.st.ArchiveTasks(ctx, store.ArchiveBatch{Before: e.clk.Now().Add(-model.DefaultArchiveAfter),
		Limit: 1, Files: dir})
	if err != nil || got.Tasks != 1 {
		t.Fatalf("ArchiveTasks = %+v, %v; want the task archived", got, err)
	}
	if _, err := e.st.Task(ctx, model.TaskID(id)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("live Task = %v; want it archived", err)
	}
	t.Run("OB-41_the_archived_task_reads_the_same", func(t *testing.T) {
		after, err := c.Task(ctx, id)
		if err != nil {
			t.Fatalf("Task(archived) = %v", err)
		}
		if diff := cmp.Diff(before, after); diff != "" {
			t.Errorf("detail changed by archiving (-before +after):\n%s", diff)
		}
	})
	t.Run("OB-41_an_unknown_task_is_still_404", func(t *testing.T) {
		var apiErr *client.Error
		if _, err := c.Task(ctx, "alpha-none"); !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
			t.Errorf("Task(unknown) = %v, want 404", err)
		}
	})
	t.Run("OB-41_a_corrupt_archive_is_a_500", func(t *testing.T) {
		ts, err := e.st.Tombstone(ctx, model.TaskID(id))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir.Path, ts.File), []byte("torn"), 0o600); err != nil {
			t.Fatal(err)
		}
		var apiErr *client.Error
		if _, err := c.Task(ctx, id); !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError ||
			apiErr.Code != wire.CodeInternal {
			t.Errorf("Task with a corrupt archive = %v, want a 500 internal", err)
		}
	})
}
