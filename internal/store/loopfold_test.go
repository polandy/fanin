package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const loopFoldMigration = "0103_task_loop_fold_phase.sql"

// The task_loop columns migration 0103 folds into the phase.
const (
	colMerging = "merging"
	colHeld    = "held"
)

// loopColumnNames lists the columns of task_loop.
func loopColumnNames(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT name FROM pragma_table_info('task_loop')`)
	if err != nil {
		t.Fatal(err)
	}
	names, err := scanAll(rows, func(r scanner) (string, error) {
		var n string
		return n, r.Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// loopOf reads the stored loop state of task id; ok is false without one.
func loopOf(t *testing.T, s *Store, id model.TaskID) (LoopState, bool) {
	t.Helper()
	all, err := s.LoopStates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range all {
		if l.TaskID == id {
			return l, true
		}
	}
	return LoopState{}, false
}

// toGating moves task id from queued to gating.
func toGating(t *testing.T, s *Store, id model.TaskID) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, id, model.TaskGating, "")
	})
}

// TestRP52LoopFlagsFoldIntoPhase covers SCENARIOS RP-52: merging and held are no task_loop columns; the stored phase
// keeps them, and the migration carries the old columns over into it.
func TestRP52LoopFlagsFoldIntoPhase(t *testing.T) {
	ctx := context.Background()

	t.Run("RP-52_task_loop_has_no_merging_or_held_column", func(t *testing.T) {
		s, _ := newStore(t)
		cols := loopColumnNames(t, s)
		for _, gone := range []string{colMerging, colHeld} {
			if slices.Contains(cols, gone) {
				t.Errorf("task_loop still has column %s", gone)
			}
		}
		for _, kept := range []string{"gate_state", "gate_phase", "go_stands"} {
			if !slices.Contains(cols, kept) {
				t.Errorf("task_loop lost column %s, a fact the phase does not hold", kept)
			}
		}
	})

	t.Run("RP-52_merging_and_held_read_back_from_the_stored_phase", func(t *testing.T) {
		s, _ := newStore(t)
		p := &statePhaser{}
		s.SetPhaser(p)
		createTasks(t, s, "t1")
		toGating(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: "t1", Merging: true, GatedHead: "h1"})
		})
		if got := phaseOf(t, s, "t1"); got != model.PhaseMerging {
			t.Fatalf("phase with a merge in flight = %q, want merging", got)
		}
		if l, _ := loopOf(t, s, "t1"); !l.Merging || l.Held || l.GatedHead != "h1" {
			t.Fatalf("loop state = %+v, want merging read back from the phase", l)
		}
		// A lease write derives again from the stored rows: the phase keeps the merge in flight.
		lease, err := s.TakeLease(ctx, LeaseRequest{Project: project, TaskID: "t1", Kind: model.LeaseReview,
			Term: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.EndLease(ctx, lease); err != nil {
			t.Fatal(err)
		}
		if got := phaseOf(t, s, "t1"); got != model.PhaseMerging {
			t.Fatalf("phase after a lease write = %q, want merging kept", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: "t1", Held: true, GatedHead: "h1"})
		})
		if l, _ := loopOf(t, s, "t1"); l.Merging || !l.Held || phaseOf(t, s, "t1") != model.PhaseMergeLocked {
			t.Fatalf("loop state = %+v in phase %s, want held in merge_locked", l, phaseOf(t, s, "t1"))
		}
		// The commit derives from the loop state just written, not from the phase stored before it.
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: "t1", GatedHead: "h1"})
		})
		if l, _ := loopOf(t, s, "t1"); l.Merging || l.Held || phaseOf(t, s, "t1") != model.PhasePROpen {
			t.Fatalf("loop state = %+v in phase %s, want neither flag in pr_open", l, phaseOf(t, s, "t1"))
		}
		if bad := p.violations(); len(bad) != 0 {
			t.Fatalf("refused changes = %v, want none", bad)
		}
	})

	t.Run("RP-52_without_a_phaser_the_flags_are_not_kept", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: "t1", Merging: true, Held: true, GatedHead: "h1"})
		})
		if l, _ := loopOf(t, s, "t1"); l.Merging || l.Held || l.GatedHead != "h1" {
			t.Fatalf("loop state without a phaser = %+v, want the head kept and no flag", l)
		}
	})

	// One case per dropped column, and a stored phase the old columns no longer give.
	for _, c := range []struct {
		name, phase, set string
		want             model.TaskPhase
		merging, held    bool
	}{
		{name: "RP-52_the_migration_folds_merging_into_the_phase", set: `merging = 1`,
			want: model.PhaseMerging, merging: true},
		{name: "RP-52_the_migration_folds_merging_over_a_stored_phase", phase: "gate_wait_ci", set: `merging = 1`,
			want: model.PhaseMerging, merging: true},
		{name: "RP-52_the_migration_folds_held_into_the_phase", set: `held = 'merge hold h1'`,
			want: model.PhaseMergeLocked, held: true},
		{name: "RP-52_the_migration_folds_held_over_a_stored_phase", phase: "waiting_go", set: `held = 'merge hold h1'`,
			want: model.PhaseMergeLocked, held: true},
		{name: "RP-52_the_migration_clears_a_merging_phase_without_the_flag", phase: "merging", set: `gate_phase = ''`},
		{name: "RP-52_the_migration_clears_a_merge_locked_phase_without_a_hold", phase: "merge_locked",
			set: `gate_phase = ''`},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fanin.db")
			old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, loopFoldMigration))
			if err != nil {
				t.Fatalf("open before the migration: %v", err)
			}
			leanEventsOn(t, old)
			createTasks(t, old, holderA, holderB)
			leanEventsOff(t, old)
			for _, q := range []string{
				`UPDATE tasks SET state = 'gating', phase = '` + c.phase + `' WHERE id = '` + holderA + `'`,
				`UPDATE task_loop SET has_loop = 1, gated_head = 'h1', ` + c.set + ` WHERE task_id = '` + holderA + `'`,
				// A queued task with the same columns keeps its phase: the flags count in gating only.
				`UPDATE tasks SET phase = 'queued' WHERE id = '` + holderB + `'`,
				`UPDATE task_loop SET has_loop = 1, ` + c.set + ` WHERE task_id = '` + holderB + `'`,
			} {
				if _, err := old.db.ExecContext(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			if err := old.Close(); err != nil {
				t.Fatal(err)
			}
			s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
			if err != nil {
				t.Fatalf("open with the migration: %v", err)
			}
			closeOnCleanup(t, s)
			if got := phaseOf(t, s, holderA); got != c.want {
				t.Fatalf("phase after the migration = %q, want %q", got, c.want)
			}
			if got := phaseOf(t, s, holderB); got != model.PhaseQueued {
				t.Fatalf("phase of the queued task = %q, want queued kept", got)
			}
			l, ok := loopOf(t, s, holderA)
			if !ok || l.Merging != c.merging || l.Held != c.held || l.GatedHead != "h1" {
				t.Fatalf("loop state after the migration = %+v (found %t), want merging %t held %t", l, ok,
					c.merging, c.held)
			}
		})
	}
}
