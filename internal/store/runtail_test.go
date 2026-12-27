package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtail"
)

// tailFileMigrationName is the file name prefix of the migration that drops runs.tail.
const tailFileMigrationName = "0090"

// TestRunHintCap: SQ-34, a run row caps its hint.
func TestRunHintCap(t *testing.T) {
	ctx := context.Background()
	t.Run("SQ-34_a_hint_is_capped_on_write", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "t1-r1", TaskID: "t1", Number: 1, Slot: 1, State: model.RunWorking,
				Hint: strings.Repeat("é", model.RunHintCap)})
		})
		r, err := s.Run(ctx, "t1-r1")
		if err != nil || len(r.Hint) > model.RunHintCap || len(r.Hint) < model.RunHintCap-1 {
			t.Errorf("hint has %d bytes, %v; want at most %d", len(r.Hint), err, model.RunHintCap)
		}
	})
}

// liveRun is the id of the rig's working run.
const (
	liveRun  model.RunID = "live"
	endedRun model.RunID = "ended"
)

// tailRig is a store at the schema before the tail file migration with runs whose tails are in runs.tail.
type tailRig struct {
	path, runsDir string
}

// permissionColumns are the run columns of the permission migration, which CreateRun and the run reads name.
var permissionColumns = map[string]string{"permission_mode": "TEXT NOT NULL DEFAULT ''",
	"permission_denials": "INTEGER NOT NULL DEFAULT 0"}

// addPermissionColumns gives a store at an older schema the permission columns; dropPermissionColumns takes them away.
func addPermissionColumns(t *testing.T, s *Store) {
	t.Helper()
	for col, def := range permissionColumns {
		if _, err := s.db.ExecContext(t.Context(), `ALTER TABLE runs ADD COLUMN `+col+` `+def); err != nil {
			t.Fatal(err)
		}
	}
}

func dropPermissionColumns(t *testing.T, s *Store) {
	t.Helper()
	for col := range permissionColumns {
		if _, err := s.db.ExecContext(t.Context(), `ALTER TABLE runs DROP COLUMN `+col); err != nil {
			t.Fatal(err)
		}
	}
}

// newTailRig creates runs in the given states with tail "<id> screen" and a run directory for each one in dirs.
func newTailRig(t *testing.T, states map[model.RunID]model.RunState, dirs ...model.RunID) tailRig {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, tailFileMigrationName))
	if err != nil {
		t.Fatal(err)
	}
	addPermissionColumns(t, old)
	leanEventsOn(t, old)
	mustTx(t, old, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
	n := 0
	for id, state := range states {
		n++
		mustTx(t, old, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: id, TaskID: "t1", Number: n, Slot: n, State: model.RunWorking})
		})
		if _, err := old.db.ExecContext(ctx, `UPDATE runs SET state = ?, tail = ? WHERE id = ?`, string(state),
			string(id)+" screen", string(id)); err != nil {
			t.Fatal(err)
		}
	}
	leanEventsOff(t, old)
	dropPermissionColumns(t, old)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	r := tailRig{path: path, runsDir: runtail.RunsDir(path)}
	for _, id := range dirs {
		if err := os.MkdirAll(runtail.RunDir(r.runsDir, id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// TestTailFileMigration: SQ-43, the upgrade writes the tails of live runs to their run directories and drops
// runs.tail.
func TestTailFileMigration(t *testing.T) {
	ctx := context.Background()
	states := map[model.RunID]model.RunState{liveRun: model.RunWorking, "held": model.RunStalled,
		endedRun: model.RunSucceeded, "gone": model.RunStarting}

	t.Run("SQ-43_live_tails_move_to_their_run_directories_and_the_column_goes", func(t *testing.T) {
		r := newTailRig(t, states, liveRun, "held", endedRun)
		var cols int
		if err := newTailRigDB(t, r).db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('runs') WHERE name = 'tail'`).Scan(&cols); err != nil || cols != 0 {
			t.Fatalf("runs.tail columns after the migration = %d, %v; want none", cols, err)
		}
		for id, want := range map[model.RunID]string{liveRun: "live screen", "held": "held screen", endedRun: ""} {
			got, err := runtail.Read(runtail.RunDir(r.runsDir, id))
			if err != nil || got != want {
				t.Errorf("tail file of %s = %q, %v; want %q", id, got, err, want)
			}
		}
		if _, err := os.Stat(runtail.RunDir(r.runsDir, "gone")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("run directory of a run without one: %v, want none created", err)
		}
	})

	t.Run("SQ-43_an_unwritable_run_directory_fails_the_open_and_migrates_nothing", func(t *testing.T) {
		r := newTailRig(t, map[model.RunID]model.RunState{liveRun: model.RunWorking})
		if err := os.MkdirAll(r.runsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(runtail.RunDir(r.runsDir, liveRun), []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(ctx, r.path, clock.NewManual(t0), r.keeper()); err == nil || !strings.Contains(err.Error(), string(liveRun)) {
			t.Fatalf("Open = %v, want an error naming the run", err)
		}
		s, err := open(ctx, r.path, clock.NewManual(t0), migrationsBefore(t, tailFileMigrationName), ReadOnly())
		if err != nil {
			t.Fatalf("the store left at the old schema does not open: %v", err)
		}
		closeOnCleanup(t, s)
	})

	t.Run("SQ-43_live_tails_without_a_tail_keeper_fail_the_open", func(t *testing.T) {
		r := newTailRig(t, map[model.RunID]model.RunState{liveRun: model.RunWorking}, liveRun)
		if _, err := Open(ctx, r.path, clock.NewManual(t0)); !errors.Is(err, ErrNoTailKeeper) {
			t.Fatalf("Open = %v, want %v", err, ErrNoTailKeeper)
		}
	})

	t.Run("SQ-43_only_ended_runs_migrate_without_a_tail_keeper", func(t *testing.T) {
		r := newTailRig(t, map[model.RunID]model.RunState{endedRun: model.RunSucceeded})
		s, err := Open(ctx, r.path, clock.NewManual(t0))
		if err != nil {
			t.Fatalf("Open = %v, want the migration through", err)
		}
		closeOnCleanup(t, s)
	})
}

// keeper is the tail keeper fanind passes for the rig's runs directory.
func (r tailRig) keeper() Option { return WithTailKeeper(runtail.Keeper(r.runsDir)) }

// newTailRigDB opens the rig's store with every migration.
func newTailRigDB(t *testing.T, r tailRig) *Store {
	t.Helper()
	s, err := Open(context.Background(), r.path, clock.NewManual(t0), r.keeper())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closeOnCleanup(t, s)
	return s
}
