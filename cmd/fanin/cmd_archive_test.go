package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// archivedConfig is a doctor config whose store archived one finished task; it returns the dir and the file.
func archivedConfig(t *testing.T) (string, string) {
	t.Helper()
	ctx := context.Background()
	dir := doctorConfig(t)
	path := filepath.Join(dir, "fanin.db")
	clk := clock.NewManual(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC))
	st := storetest.OpenFile(t, path, clk, nil)
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: projAlpha + "-1", Project: projAlpha, Title: "t", Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, s := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
			if err := tx.SetTaskState(ctx, projAlpha+"-1", s, ""); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	clk.Advance(model.DefaultArchiveAfter + model.Day)
	a, err := st.ArchiveTasks(ctx, store.ArchiveBatch{Before: clk.Now().Add(-model.DefaultArchiveAfter), Limit: 1,
		Files: archive.Dir{Path: archive.DirOf(path)}})
	if err != nil || a.Tasks != 1 {
		t.Fatalf("ArchiveTasks = %+v, %v", a, err)
	}
	return dir, filepath.Join(archive.DirOf(path), projAlpha+"-2026-11"+archive.FileSuffix)
}

// TestArchiveVerifyOB44: see SCENARIOS OB-44. fanin archive verify re-reads every file and reports its counts; a
// corrupt file or a tombstone without its file fails.
func TestArchiveVerifyOB44(t *testing.T) {
	t.Run("OB-44_a_sound_archive_reports_its_counts", func(t *testing.T) {
		dir, _ := archivedConfig(t)
		code, out, errOut := runArgs(t, defaultRegistry, nil, flagConfig, dir, "archive", "verify")
		if code != cli.ExitOK || !strings.Contains(out, "1 files, 1 archived tasks, 0 problems") ||
			!strings.Contains(out, "1 tasks") || !strings.Contains(out, "tasks=1") {
			t.Errorf("archive verify = %d %q %q; want the counts", code, out, errOut)
		}
	})
	t.Run("OB-44_a_corrupt_file_fails", func(t *testing.T) {
		dir, file := archivedConfig(t)
		if err := os.WriteFile(file, []byte("torn"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, _ := runArgs(t, defaultRegistry, nil, flagConfig, dir, "archive", "verify")
		if code == cli.ExitOK || !strings.Contains(out, "UNREADABLE") {
			t.Errorf("archive verify = %d %q; want a failure naming the unreadable file", code, out)
		}
	})
	t.Run("OB-44_a_lost_file_or_line_fails", func(t *testing.T) {
		dir, file := archivedConfig(t)
		if err := (archive.Dir{Path: filepath.Dir(file)}).Merge(projAlpha+"-2026-10"+archive.FileSuffix, nil); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(file, file+".moved"); err != nil {
			t.Fatal(err)
		}
		code, out, _ := runArgs(t, defaultRegistry, nil, flagConfig, dir, "archive", "verify")
		if code == cli.ExitOK || !strings.Contains(out, "MISSING: archive file") {
			t.Errorf("archive verify = %d %q; want the lost file named", code, out)
		}
		if err := (archive.Dir{Path: filepath.Dir(file)}).Merge(filepath.Base(file), nil); err != nil {
			t.Fatal(err)
		}
		code, out, _ = runArgs(t, defaultRegistry, nil, flagConfig, dir, "archive", "verify")
		if code == cli.ExitOK || !strings.Contains(out, "holds no line") {
			t.Errorf("archive verify = %d %q; want the lost line named", code, out)
		}
	})
	t.Run("OB-44_usage", func(t *testing.T) {
		for _, args := range [][]string{{"archive"}, {"archive", "run"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, append([]string{flagConfig, t.TempDir()}, args...)...); code != cli.ExitUsage {
				t.Errorf("%v = %d, want usage", args, code)
			}
		}
		if code, _, _ := runArgs(t, defaultRegistry, map[string]string{envConfig: ""}, "archive", "verify"); code != cli.ExitUsage {
			t.Errorf("archive verify without a config = %d, want usage", code)
		}
	})
}

// TestBackupArchiveOB45: see SCENARIOS OB-45. fanin backup copies the archive directory beside the store backups.
func TestBackupArchiveOB45(t *testing.T) {
	t.Run("OB-45_the_archive_files_are_copied", func(t *testing.T) {
		dir, file := archivedConfig(t)
		bdir := t.TempDir()
		code, out, errOut := runArgs(t, defaultRegistry, nil, flagConfig, dir, "backup", "--dir", bdir)
		if code != cli.ExitOK || !strings.Contains(out, "(1 archive files)") {
			t.Fatalf("backup = %d %q %q; want the archive copied", code, out, errOut)
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(bdir, archive.DirName, filepath.Base(file)))
		if err != nil || string(got) != string(want) {
			t.Errorf("archive backup = %d bytes, %v; want a copy of %d bytes", len(got), err, len(want))
		}
	})
	t.Run("OB-45_an_unreadable_archive_fails_the_backup", func(t *testing.T) {
		dir, _ := archivedConfig(t)
		bdir := t.TempDir()
		if err := os.WriteFile(filepath.Join(bdir, archive.DirName), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if code, out, _ := runArgs(t, defaultRegistry, nil, flagConfig, dir, "backup", "--dir", bdir); code == cli.ExitOK {
			t.Errorf("backup into a blocked archive directory = %d %q; want a failure", code, out)
		}
	})
}
