package runtail

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunTail covers SCENARIOS SQ-41 and SQ-42.
func TestRunTail(t *testing.T) {
	t.Run("SQ-41_a_written_tail_reads_back", func(t *testing.T) {
		dir := t.TempDir()
		for _, text := range []string{"first\nscreen", "second screen"} {
			if err := Write(dir, text); err != nil {
				t.Fatal(err)
			}
			got, err := Read(dir)
			if err != nil || got != text {
				t.Errorf("Read = %q, %v; want %q", got, err, text)
			}
		}
	})

	t.Run("SQ-41_a_missing_file_is_an_empty_tail", func(t *testing.T) {
		got, err := Read(t.TempDir())
		if err != nil || got != "" {
			t.Errorf("Read = %q, %v; want an empty tail", got, err)
		}
	})

	t.Run("SQ-41_a_missing_run_directory_is_an_empty_tail", func(t *testing.T) {
		got, err := Read(filepath.Join(t.TempDir(), "swept"))
		if err != nil || got != "" {
			t.Errorf("Read = %q, %v; want an empty tail", got, err)
		}
	})

	t.Run("SQ-41_an_unreadable_tail_is_an_error", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(Path(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(dir); err == nil {
			t.Error("Read of a directory in place of the file = nil error, want one")
		}
	})

	t.Run("SQ-42_a_half_written_temp_file_is_never_read", func(t *testing.T) {
		dir := t.TempDir()
		if err := Write(dir, "whole screen"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(Path(dir)+".tmp-123", []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Read(dir)
		if err != nil || got != "whole screen" {
			t.Errorf("Read = %q, %v; want the last whole write", got, err)
		}
	})

	t.Run("SQ-42_a_missing_run_directory_fails_the_write_and_creates_none", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "swept")
		if err := Write(dir, "late screen"); err == nil {
			t.Error("Write into a swept run directory = nil error, want one")
		}
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("run directory after the write: %v, want it still gone", err)
		}
	})
}

func TestKeeper(t *testing.T) {
	t.Run("SQ-43_the_keeper_writes_into_an_existing_run_directory", func(t *testing.T) {
		runs := t.TempDir()
		if err := os.Mkdir(RunDir(runs, "r1"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := Keeper(runs)("r1", "screen"); err != nil {
			t.Fatal(err)
		}
		if got, err := Read(RunDir(runs, "r1")); err != nil || got != "screen" {
			t.Errorf("Read = %q, %v; want the kept tail", got, err)
		}
	})

	t.Run("SQ-43_the_keeper_skips_a_run_without_a_directory", func(t *testing.T) {
		runs := t.TempDir()
		if err := Keeper(runs)("r1", "screen"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(RunDir(runs, "r1")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("run directory: %v, want none created", err)
		}
	})

	t.Run("SQ-43_an_unwritable_run_directory_is_an_error_with_the_fix", func(t *testing.T) {
		runs := t.TempDir()
		if err := os.WriteFile(RunDir(runs, "r1"), []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Keeper(runs)("r1", "screen"); err == nil || !strings.Contains(err.Error(), "writable directory") {
			t.Errorf("Keeper = %v, want an error naming the fix", err)
		}
	})
}

func TestRunDir(t *testing.T) {
	t.Run("SQ-41_the_run_directory_is_below_the_runs_directory_next_to_the_store", func(t *testing.T) {
		if got, want := RunsDir("/var/lib/fanin/fanin.db"), "/var/lib/fanin/runs"; got != want {
			t.Errorf("RunsDir = %q, want %q", got, want)
		}
		if got, want := RunDir("/var/lib/fanin/runs", "t1-run-1"), "/var/lib/fanin/runs/t1-run-1"; got != want {
			t.Errorf("RunDir = %q, want %q", got, want)
		}
		if got, want := Path("/r/t1-run-1"), "/r/t1-run-1/tail.txt"; got != want {
			t.Errorf("Path = %q, want %q", got, want)
		}
	})
}
