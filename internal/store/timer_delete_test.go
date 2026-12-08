package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

const timerDeleteMigration = "0064"

func timerRows(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM timers`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// see SCENARIOS SQ-29: a disarmed timer, fired or dropped, leaves no row; the armed ones stay.
func TestSQ29DisarmDeletesTheRow(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	var fired, dropped string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		if fired, err = tx.ArmTimer(ctx, Timer{Project: project, Kind: timerPoll, DueAt: t0}); err != nil {
			return err
		}
		if dropped, err = tx.ArmTimer(ctx, Timer{Project: project, Kind: timerPoll, DueAt: t0.Add(time.Hour)}); err != nil {
			return err
		}
		_, err = tx.ArmTimer(ctx, Timer{ID: "kept", Project: project, Kind: timerPoll, DueAt: t0.Add(time.Hour)})
		return err
	})
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.DisarmTimer(ctx, fired); err != nil {
			return err
		}
		return tx.DisarmTimer(ctx, dropped)
	})
	if got := timerRows(t, s); got != 1 {
		t.Errorf("timer rows = %d, want only the armed one", got)
	}
	armed, err := s.ArmedTimers(ctx)
	if err != nil || len(armed) != 1 || armed[0].ID != "kept" {
		t.Errorf("armed timers = %+v, %v; want only kept", armed, err)
	}
}

// see SCENARIOS SQ-29: a delete that fails rolls the whole state change back.
func TestSQ29FailedDisarmRollsBack(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		id, err = tx.ArmTimer(ctx, Timer{Project: project, Kind: timerPoll, DueAt: t0})
		return err
	})
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fault BEFORE DELETE ON timers
		BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
		t.Fatal(err)
	}
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.ArmTimer(ctx, Timer{ID: "next", Project: project, Kind: timerPoll, DueAt: t0}); err != nil {
			return err
		}
		return tx.DisarmTimer(ctx, id)
	})
	if err == nil {
		t.Fatal("Transition with a failing delete = nil, want the error")
	}
	armed, err := s.ArmedTimers(ctx)
	if err != nil || len(armed) != 1 || armed[0].ID != id {
		t.Errorf("armed timers = %+v, %v; want the old timer only, no next", armed, err)
	}
}

// see SCENARIOS SQ-29: the migration deletes the disarmed rows and keeps the armed ones.
func TestSQ29MigrationDeletesDisarmedTimers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fanin.db")
	ctx := context.Background()
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, timerDeleteMigration))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.ExecContext(ctx, `INSERT INTO timers (id, project, task_id, kind, due_at, created_at, disarmed_at)
		VALUES ('a', 'alpha', '', 'poll', 5, 1, 0), ('b', 'alpha', '', 'poll', 6, 1, 7), ('c', 'alpha', '', 'poll', 7, 1, 8)`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, path, clock.NewManual(t0))
	if got := timerRows(t, s); got != 1 {
		t.Errorf("timer rows after the migration = %d, want the armed one", got)
	}
	armed, err := s.ArmedTimers(ctx)
	if err != nil || len(armed) != 1 || armed[0].ID != "a" {
		t.Errorf("armed timers = %+v, %v; want a", armed, err)
	}
}
