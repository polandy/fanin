package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

// migrationsUpTo is a migration set with n one-table migrations.
func migrationsUpTo(n int) fstest.MapFS {
	fsys := fstest.MapFS{}
	for i := 1; i <= n; i++ {
		fsys[fmt.Sprintf("migrations/%04d_t%d.sql", i, i)] = &fstest.MapFile{Data: []byte(fmt.Sprintf("CREATE TABLE t%d (x INTEGER);", i))}
	}
	return fsys
}

func backupNames(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, n := range dirEntries(t, dir) {
		if strings.HasSuffix(n, ".bak") {
			out = append(out, n)
		}
	}
	return out
}

// TestPreMigrationBackupRotation covers SCENARIOS SQ-11: only the newest MigrationBackupsKept pre-N-to-M backups stay.
func TestPreMigrationBackupRotation(t *testing.T) {
	ctx := context.Background()

	t.Run("SQ-11_three_migrations_in_a_row_leave_two_backups", func(t *testing.T) {
		path := migratedTo(t, migrationsUpTo(1))
		dir := filepath.Dir(path)
		other := []string{"fanin.db.pre-1-to-2.bak.old", "fanin.db.pre-x-to-2.bak", "other.db.pre-1-to-2.bak", "fanin.db.pre-1-to-2.bak~"}
		for _, n := range other {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var logs bytes.Buffer
		for n := 2; n <= 4; n++ {
			s, err := open(ctx, path, clock.NewManual(t0), migrationsUpTo(n), WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
		want := []string{"fanin.db.pre-2-to-3.bak", "fanin.db.pre-3-to-4.bak"}
		var got []string
		for _, n := range backupNames(t, dir) {
			if !contains(other, n) {
				got = append(got, n)
			}
		}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("backups (-want +got):\n%s", d)
		}
		for _, n := range other {
			if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
				t.Errorf("file %s with a different name was touched: %v", n, err)
			}
		}
		if !strings.Contains(logs.String(), "fanin.db.pre-1-to-2.bak") {
			t.Errorf("log %q does not name the deleted backup", logs.String())
		}
	})

	t.Run("SQ-11_a_failed_deletion_is_logged_and_open_succeeds", func(t *testing.T) {
		path := migratedTo(t, migrationsUpTo(1))
		prev := removeBackup
		removeBackup = func(string) error { return errors.New("denied") }
		t.Cleanup(func() { removeBackup = prev })
		if err := os.WriteFile(path+".pre-0-to-1.bak", []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		var logs bytes.Buffer
		for n := 2; n <= 3; n++ {
			s, err := open(ctx, path, clock.NewManual(t0), migrationsUpTo(n), WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
			if err != nil {
				t.Fatalf("open to %d: %v", n, err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "pre-0-to-1.bak") {
			t.Errorf("log %q lacks a warning naming the backup that could not be deleted", logs.String())
		}
	})

	t.Run("SQ-11_an_unreadable_directory_is_logged", func(t *testing.T) {
		var logs bytes.Buffer
		rotateMigrationBackups(slog.New(slog.NewTextHandler(&logs, nil)), filepath.Join(t.TempDir(), "missing", "fanin.db"))
		if !strings.Contains(logs.String(), "level=WARN") {
			t.Errorf("log %q lacks a warning for the unreadable directory", logs.String())
		}
	})
}

// TestPreMigrationBackupFreeSpace covers SCENARIOS SQ-11: too little free space writes no backup and runs no migration.
func TestPreMigrationBackupFreeSpace(t *testing.T) {
	ctx := context.Background()
	path := migratedTo(t, migrationsUpTo(1))
	dir := filepath.Dir(path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("SQ-11_too_little_space_is_ErrMigration_with_both_sizes", func(t *testing.T) {
		probe := func(string) (uint64, error) { return 10, nil }
		_, err := open(ctx, path, clock.NewManual(t0), migrationsUpTo(2), WithFreeSpace(probe))
		if !errors.Is(err, ErrMigration) {
			t.Fatalf("open = %v, want ErrMigration", err)
		}
		for _, w := range []string{"10 bytes free", fmt.Sprintf("%d", info.Size()), dir} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("error %q does not name %q", err, w)
			}
		}
		if n := backupNames(t, dir); len(n) != 0 {
			t.Errorf("backups after the refused migration: %v", n)
		}
		s, err := open(ctx, path, clock.NewManual(t0), migrationsUpTo(1), ReadOnly())
		if err != nil {
			t.Fatalf("schema is no longer version 1: %v", err)
		}
		_ = s.Close()
	})

	t.Run("SQ-11_a_failing_probe_is_an_error_not_a_verdict", func(t *testing.T) {
		probe := func(string) (uint64, error) { return 0, errors.New("statfs boom") }
		_, err := open(ctx, path, clock.NewManual(t0), migrationsUpTo(2), WithFreeSpace(probe))
		if !errors.Is(err, ErrMigration) || !strings.Contains(err.Error(), "statfs boom") {
			t.Fatalf("open = %v, want ErrMigration naming the probe error", err)
		}
	})

	t.Run("SQ-11_enough_space_migrates", func(t *testing.T) {
		probe := func(string) (uint64, error) { return 1 << 40, nil }
		s, err := open(ctx, path, clock.NewManual(t0), migrationsUpTo(2), WithFreeSpace(probe))
		if err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
	})

	t.Run("SQ-11_the_default_probe_reads_the_directory", func(t *testing.T) {
		free, err := diskFree(dir)
		if err != nil || free == 0 {
			t.Errorf("diskFree(%s) = %d, %v; want a positive size", dir, free, err)
		}
		if _, err := diskFree(filepath.Join(dir, "missing")); err == nil {
			t.Error("diskFree of a missing directory = nil, want an error")
		}
	})
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// TestListMigrationBackups covers SCENARIOS SQ-11: the listing names exact-pattern files, oldest first, with sizes.
func TestListMigrationBackups(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "fanin.db")
	for n, data := range map[string]string{"fanin.db.pre-2-to-10.bak": "abc", "fanin.db.pre-1-to-2.bak": "ab", "fanin.db.pre-1-to-2.bak.x": "z"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ListMigrationBackups(filepath.Join(dir, "missing", "fanin.db")); err == nil {
		t.Error("ListMigrationBackups of a missing directory = nil, want an error")
	}
	got, err := ListMigrationBackups(db)
	if err != nil {
		t.Fatal(err)
	}
	want := []BackupFile{{Path: db + ".pre-1-to-2.bak", Size: 2}, {Path: db + ".pre-2-to-10.bak", Size: 3}}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("backups (-want +got):\n%s", d)
	}
}
