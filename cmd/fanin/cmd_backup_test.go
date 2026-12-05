package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/store"
)

func useBackupClock(t *testing.T, at time.Time) {
	t.Helper()
	prev := backupClock
	backupClock = clock.NewManual(at)
	t.Cleanup(func() { backupClock = prev })
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	slices.Sort(out)
	return out
}

// TestBackupCommand covers SCENARIOS SQ-12 and SQ-13.
func TestBackupCommand(t *testing.T) {
	at := time.Date(2026, 12, 5, 3, 4, 5, 0, time.UTC)

	t.Run("SQ-12_default_dir_is_backups_next_to_the_store", func(t *testing.T) {
		useBackupClock(t, at)
		dir := doctorConfig(t)
		code, out, errOut := runArgs(t, defaultRegistry, nil, flagConfig, dir, "backup")
		if code != cli.ExitOK {
			t.Fatalf("backup = %d %q %q", code, out, errOut)
		}
		want := filepath.Join(dir, "backups", "fanin-20261205T030405Z.db")
		if d := cmp.Diff([]string{filepath.Base(want)}, names(t, filepath.Dir(want))); d != "" {
			t.Errorf("backups (-want +got):\n%s", d)
		}
		st, err := store.Open(context.Background(), want, clock.NewManual(at), store.ReadOnly())
		if err != nil {
			t.Fatalf("open the backup: %v", err)
		}
		_ = st.Close()
	})

	t.Run("SQ-13_keep_prunes_only_fanin_backups", func(t *testing.T) {
		useBackupClock(t, at)
		dir := doctorConfig(t)
		bdir := t.TempDir()
		others := []string{"notes.txt", "other.db", "fanin-old.db.bak", "fanin-manual.db"}
		old := []string{"fanin-20261201T000000Z.db", "fanin-20261202T000000Z.db", "fanin-20261203T000000Z.db"}
		for _, n := range append(slices.Clone(others), old...) {
			if err := os.WriteFile(filepath.Join(bdir, n), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		code, out, errOut := runArgs(t, defaultRegistry, nil, flagConfig, dir, "backup", "--dir", bdir, "--keep", strconv.Itoa(2))
		if code != cli.ExitOK {
			t.Fatalf("backup = %d %q %q", code, out, errOut)
		}
		want := append(slices.Clone(others), "fanin-20261203T000000Z.db", "fanin-20261205T030405Z.db")
		slices.Sort(want)
		if d := cmp.Diff(want, names(t, bdir)); d != "" {
			t.Errorf("backup dir (-want +got):\n%s", d)
		}
	})

	t.Run("SQ-13_keep_below_one_is_a_usage_error", func(t *testing.T) {
		code, _, _ := runArgs(t, defaultRegistry, nil, flagConfig, doctorConfig(t), "backup", "--keep", "0")
		if code != cli.ExitUsage {
			t.Errorf("backup --keep 0 = %d, want %d", code, cli.ExitUsage)
		}
	})
}
