package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

func openTaskIDs(t *testing.T, r Reader) []model.TaskID {
	t.Helper()
	tasks, err := r.OpenTasks(context.Background())
	if err != nil {
		t.Fatalf("Reader.OpenTasks: %v", err)
	}
	var ids []model.TaskID
	for _, tk := range tasks {
		ids = append(ids, tk.ID)
	}
	return ids
}

// TestReadPool covers SCENARIOS SQ-37 and SQ-38.
func TestReadPool(t *testing.T) {
	ctx := context.Background()

	t.Run("SQ-37_held_read_does_not_block_a_write", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		if got := s.reads.db.Stats().MaxOpenConnections; got != ReadPoolConns {
			t.Errorf("read pool max open connections = %d, want %d", got, ReadPoolConns)
		}
		tx, err := s.reads.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`).Scan(&held); err != nil {
			t.Fatal(err)
		}
		r := s.Reader()
		changed := r.Changed()
		createTasks(t, s, "t2")
		select {
		case <-changed:
		default:
			t.Error("Reader.Changed did not fire on the write store's commit")
		}
		if d := cmp.Diff([]model.TaskID{"t1", "t2"}, openTaskIDs(t, r)); d != "" {
			t.Errorf("a read beside the held one misses the write (-want +got):\n%s", d)
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks`).Scan(&held); err != nil {
			t.Fatal(err)
		}
		if held != 1 {
			t.Errorf("held read sees %d tasks, want its snapshot of 1", held)
		}
	})

	t.Run("SQ-38_reader_has_no_write_method", func(t *testing.T) {
		s, _ := newStore(t)
		rt := reflect.TypeOf(s.Reader())
		for _, m := range []string{"Transition", "CreateTask", "AppendEvent", "Backup", "Close"} {
			if _, ok := rt.MethodByName(m); ok {
				t.Errorf("the Reader's value has write method %s", m)
			}
		}
	})

	t.Run("SQ-38_raw_exec_on_the_pool_fails_read_only", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.reads.db.ExecContext(ctx, `DELETE FROM tasks`); err == nil {
			t.Error("a raw write on the read pool succeeded, want a read-only error")
		}
		createTasks(t, s, "t1")
		if _, err := s.reads.db.ExecContext(ctx, `UPDATE tasks SET title = 'x'`); err == nil {
			t.Error("a raw update on the read pool succeeded, want a read-only error")
		}
		tk, err := s.Reader().Task(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if tk.Title != "title t1" {
			t.Errorf("title = %q after a refused write, want %q", tk.Title, "title t1")
		}
	})
}

// TestReadPoolOpenClose covers SCENARIOS SQ-39.
func TestReadPoolOpenClose(t *testing.T) {
	ctx := context.Background()

	t.Run("SQ-39_read_only_open_of_a_missing_file_fails", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing.db")
		s, err := Open(ctx, path, clock.NewManual(t0), ReadOnly())
		if err == nil {
			_ = s.Close()
			t.Fatal("read-only Open of a missing file succeeded, want an error")
		}
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stat %s = %v, want it not created", path, err)
		}
	})

	t.Run("SQ-39_read_pool_closes_with_the_store", func(t *testing.T) {
		clk := clock.NewManual(t0)
		path := filepath.Join(t.TempDir(), "fanin.db")
		seedFresh(t, path)
		s, err := Open(ctx, path, clk)
		if err != nil {
			t.Fatal(err)
		}
		r := s.Reader()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := r.OpenTasks(ctx); err == nil {
			t.Error("a read on the Reader after Close succeeded, want an error")
		}
	})
}
