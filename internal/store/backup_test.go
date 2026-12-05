package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// snapshot is everything the restore test reads back through the store's read API.
type snapshot struct {
	Tasks     []model.Task
	Runs      []model.Run
	Events    []model.Event
	Questions []model.OwnerQuestion
	Decisions []model.Decision
}

func readSnapshot(t *testing.T, s *Store) snapshot {
	t.Helper()
	ctx := context.Background()
	tasks, err := s.ProjectTasks(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	var snap snapshot
	snap.Tasks = tasks
	for _, tk := range tasks {
		runs, err := s.Runs(ctx, tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		evs, err := s.Events(ctx, tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		qs, err := s.TaskQuestions(ctx, tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		snap.Runs, snap.Events, snap.Questions = append(snap.Runs, runs...), append(snap.Events, evs...), append(snap.Questions, qs...)
	}
	if snap.Decisions, err = s.Decisions(ctx, false); err != nil {
		t.Fatal(err)
	}
	return snap
}

// TestBackupRestore: a backup opened as a fresh store reads back every row; see SCENARIOS SQ-8.
func TestBackupRestore(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	createTasks(t, s, "t1", "t2", "t3", "t4")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, step := range []struct {
			id model.TaskID
			to model.TaskState
		}{{"t2", model.TaskRunning}, {"t3", model.TaskRunning}, {"t3", model.TaskNeedsOwner}, {"t4", model.TaskCanceled}} {
			if err := tx.SetTaskState(ctx, step.id, step.to, "restore test"); err != nil {
				return err
			}
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t2", Number: 1}); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "t3", Number: 1}); err != nil {
			return err
		}
		if _, err := tx.AskQuestion(ctx, question("t3")); err != nil {
			return err
		}
		_, err := tx.AddDecision(ctx, model.Decision{TaskID: "t2", RunID: "r1", Project: project, Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
		return err
	})
	clk.Advance(time.Minute)
	want := readSnapshot(t, s)
	if len(want.Tasks) != 4 || len(want.Runs) != 2 || len(want.Questions) != 1 || len(want.Decisions) != 1 {
		t.Fatalf("seed = %d tasks, %d runs, %d questions, %d decisions; want 4, 2, 1, 1",
			len(want.Tasks), len(want.Runs), len(want.Questions), len(want.Decisions))
	}

	dest := filepath.Join(t.TempDir(), "copy.db")
	if err := s.Backup(ctx, dest); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	restored, err := Open(ctx, dest, clock.NewManual(t0))
	if err != nil {
		t.Fatalf("open the backup: %v", err)
	}
	closeOnCleanup(t, restored)
	if d := cmp.Diff(want, readSnapshot(t, restored)); d != "" {
		t.Errorf("restored store (-want +got):\n%s", d)
	}
}

// TestBackupFailure covers SCENARIOS SQ-9: a backup that cannot be written leaves no file and returns an error.
func TestBackupFailure(t *testing.T) {
	ctx := context.Background()
	t.Run("SQ-9_unwritable_directory_leaves_no_file", func(t *testing.T) {
		s, _ := newStore(t)
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		dest := filepath.Join(dir, "copy.db")
		err := s.Backup(ctx, dest)
		if err == nil || !strings.Contains(err.Error(), dir) {
			t.Fatalf("Backup = %v, want an error naming %s", err, dir)
		}
		if left := dirEntries(t, dir); len(left) != 0 {
			t.Errorf("directory holds %v after a failed backup, want nothing", left)
		}
	})
	t.Run("SQ-9_canceled_backup_leaves_no_file", func(t *testing.T) {
		s, _ := newStore(t)
		dir := t.TempDir()
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := s.Backup(canceled, filepath.Join(dir, "copy.db")); !errors.Is(err, context.Canceled) {
			t.Fatalf("Backup = %v, want context.Canceled", err)
		}
		if left := dirEntries(t, dir); len(left) != 0 {
			t.Errorf("directory holds %v after a canceled backup, want nothing", left)
		}
	})
	t.Run("SQ-9_failed_rename_removes_the_temp_file", func(t *testing.T) {
		s, _ := newStore(t)
		dir := t.TempDir()
		dest := filepath.Join(dir, "copy.db")
		blockRename(t, dest)
		if err := s.Backup(ctx, dest); err == nil {
			t.Fatal("Backup over a directory = nil, want an error")
		}
		if left := dirEntries(t, dir); len(left) != 1 || left[0] != "copy.db" {
			t.Errorf("directory holds %v, want only the blocking copy.db", left)
		}
	})
}

// TestOpenRefusesACorruptFile: a damaged database is ErrCorrupt naming the file and the
// restore section; see SCENARIOS SQ-10.
func TestOpenRefusesACorruptFile(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, path string)
	}{
		{"SQ-10_damaged_table_page", func(t *testing.T, path string) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			const pageSize = 4096
			for i := pageSize; i < len(data); i++ {
				data[i] = 0xA5
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"SQ-10_wrong_freelist_count", func(t *testing.T, path string) {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			const freelistCountOffset = 36
			if _, err := f.WriteAt([]byte{0, 0, 0, 9}, freelistCountOffset); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}},
		{"SQ-10_not_a_database", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(strings.Repeat("not sqlite ", 1000)), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fanin.db")
			seedFresh(t, path)
			tc.damage(t, path)
			_, err := Open(ctx, path, clock.NewManual(t0))
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("Open = %v, want ErrCorrupt", err)
			}
			for _, part := range []string{path, RestoreDoc} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not name %q", err, part)
				}
			}
		})
	}
}

// TestPreMigrationBackup covers SCENARIOS SQ-11: Open copies the database before it migrates, and a failed copy
// applies no migration.
func TestPreMigrationBackup(t *testing.T) {
	ctx := context.Background()
	one := fstest.MapFS{mig1: {Data: []byte("CREATE TABLE a (x INTEGER);")}}
	two := fstest.MapFS{mig1: one[mig1], mig2: {Data: []byte("CREATE TABLE b (x INTEGER);")}}

	t.Run("SQ-11_pending_migrations_are_preceded_by_a_backup", func(t *testing.T) {
		path := migratedTo(t, one)
		s, err := open(ctx, path, clock.NewManual(t0), two)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if v := schemaVersion(t, s); v != 2 {
			t.Errorf("schema version = %d, want 2", v)
		}
		bak, err := open(ctx, path+".pre-1-to-2.bak", clock.NewManual(t0), one, ReadOnly())
		if err != nil {
			t.Fatalf("open the pre-migration backup: %v", err)
		}
		defer func() { _ = bak.Close() }()
		if v := schemaVersion(t, bak); v != 1 {
			t.Errorf("backup schema version = %d, want 1", v)
		}
	})
	t.Run("SQ-11_no_backup_without_pending_migrations", func(t *testing.T) {
		path := migratedTo(t, two)
		s, err := open(ctx, path, clock.NewManual(t0), two)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		for _, n := range dirEntries(t, filepath.Dir(path)) {
			if strings.HasSuffix(n, ".bak") {
				t.Errorf("found backup %s without pending migrations", n)
			}
		}
	})
	t.Run("SQ-11_failed_backup_applies_no_migration", func(t *testing.T) {
		path := migratedTo(t, one)
		blockRename(t, path+".pre-1-to-2.bak")
		if _, err := open(ctx, path, clock.NewManual(t0), two); err == nil || !strings.Contains(err.Error(), ".pre-1-to-2.bak") {
			t.Fatalf("open = %v, want the backup error naming the .bak file", err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), one, ReadOnly())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if v := schemaVersion(t, s); v != 1 {
			t.Errorf("schema version after the failed backup = %d, want 1", v)
		}
	})
}

// blockRename puts a non-empty directory at path, so renaming a file onto it fails.
func blockRename(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// TestBackupReadOnly: a read-only store backs up and still refuses writes; see SCENARIOS SQ-8.
func TestBackupReadOnly(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	seedFresh(t, path)
	s, err := Open(ctx, path, clock.NewManual(t0), ReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	closeOnCleanup(t, s)
	if err := s.Backup(ctx, filepath.Join(t.TempDir(), "copy.db")); err != nil {
		t.Fatalf("Backup of a read-only store: %v", err)
	}
	if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) }); err == nil {
		t.Error("write after the backup = nil, want the read-only error")
	}
}

// TestCheckAnswers: any answer but a single "ok" is ErrCorrupt, and an unreadable one is an error, never a verdict.
func TestCheckAnswers(t *testing.T) {
	ctx := context.Background()
	t.Run("SQ-10_an_answer_other_than_ok_is_corrupt", func(t *testing.T) {
		s, _ := newStore(t)
		if err := check(ctx, s.db, "fanin.db", "user_version"); !errors.Is(err, ErrCorrupt) {
			t.Errorf("check = %v, want ErrCorrupt", err)
		}
	})
	t.Run("SQ-10_an_unreadable_answer_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		err := check(ctx, s.db, "fanin.db", "quick_check")
		if err == nil || errors.Is(err, ErrCorrupt) {
			t.Errorf("check on a closed store = %v, want an error that is not ErrCorrupt", err)
		}
	})
}
