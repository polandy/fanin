package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	inhOld  = "old"
	inhRepl = "repl"
	inhDup  = "dup"
	inhKey  = "ci:TestA"
)

// seedInherit makes a high fix-lane task old with a cause and a duplicate, and a normal replacement repl.
func seedInherit(t *testing.T, s *Store, oldInLane bool) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		o := task(inhOld)
		o.Priority = model.PriorityHigh
		if oldInLane {
			o = laneTask(inhOld)
			o.Priority = model.PriorityHigh
		}
		if err := tx.CreateTask(ctx, o); err != nil {
			return err
		}
		if err := tx.SetFixCause(ctx, inhOld, model.FixCause{Key: inhKey, Tests: []string{testA}}); err != nil {
			return err
		}
		r := task(inhRepl)
		r.Priority = model.PriorityNormal
		if err := tx.CreateTask(ctx, r); err != nil {
			return err
		}
		if err := tx.CreateTask(ctx, task(inhDup)); err != nil {
			return err
		}
		_, err := tx.tx.ExecContext(ctx, `UPDATE tasks SET duplicate_of = ? WHERE id = ?`, inhOld, inhDup)
		return err
	})
}

func TestInheritFix(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-63_the_replacement_takes_the_lane_place_cause_duplicates_and_priority", func(t *testing.T) {
		s, _ := newStore(t)
		seedInherit(t, s, true)
		before, err := s.Task(ctx, inhOld)
		if err != nil {
			t.Fatal(err)
		}
		var cause model.FixCause
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.InheritFix(ctx, inhOld, inhRepl); err != nil {
				return err
			}
			c, ok, err := tx.FixCause(ctx, inhRepl)
			if err == nil && !ok {
				err = errors.New("no cause on the replacement")
			}
			cause = c
			return err
		})
		r, err := s.Task(ctx, inhRepl)
		if err != nil {
			t.Fatal(err)
		}
		if !r.FixLane || !r.OwnerTask || r.FixLaneSeq != before.FixLaneSeq || r.Priority != model.PriorityHigh {
			t.Errorf("repl lane %v owner %v seq %d prio %q, want lane, owner, seq %d, high", r.FixLane, r.OwnerTask,
				r.FixLaneSeq, r.Priority, before.FixLaneSeq)
		}
		if diff := cmp.Diff(model.FixCause{Key: inhKey, Tests: []string{testA}, Files: []string{}}, cause); diff != "" {
			t.Errorf("cause (-want +got):\n%s", diff)
		}
		d, err := s.Task(ctx, inhDup)
		if err != nil || d.DuplicateOf != inhRepl {
			t.Errorf("dup duplicate_of %q %v, want %q", d.DuplicateOf, err, inhRepl)
		}
	})
	t.Run("OA-63_a_task_outside_the_lane_hands_on_no_lane_and_a_lower_priority_is_kept", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			o := task(inhOld)
			o.Priority = model.PriorityLow
			if err := tx.CreateTask(ctx, o); err != nil {
				return err
			}
			r := task(inhRepl)
			r.Priority = model.PriorityNormal
			if err := tx.CreateTask(ctx, r); err != nil {
				return err
			}
			return tx.InheritFix(ctx, inhOld, inhRepl)
		})
		r, err := s.Task(ctx, inhRepl)
		if err != nil || r.FixLane || r.Priority != model.PriorityNormal {
			t.Errorf("repl lane %v prio %q %v, want no lane and normal", r.FixLane, r.Priority, err)
		}
	})
	t.Run("LR-30_a_learn_task_hands_on_no_priority", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			o := task(inhOld)
			o.Priority, o.Labels = model.PriorityHigh, []string{model.LabelLearn}
			if err := tx.CreateTask(ctx, o); err != nil {
				return err
			}
			if err := tx.CreateTask(ctx, task(inhRepl)); err != nil {
				return err
			}
			return tx.InheritFix(ctx, inhOld, inhRepl)
		})
		r, err := s.Task(ctx, inhRepl)
		if err != nil || r.Priority != model.PriorityNormal {
			t.Fatalf("repl priority %q %v, want normal", r.Priority, err)
		}
		parked := []model.OpenPR{{Task: "p", PR: 1, Class: model.ClassParked, Unpark: model.UnparkOwner}}
		if a := model.Admit(r, parked, model.Limits{Active: 9, Parked: 1}, false); !a.Ceiling {
			t.Errorf("Admit = %+v, want the replacement to wait at the parked limit", a)
		}
	})
	t.Run("OA-63_an_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, inhOld)
		for _, pair := range [][2]model.TaskID{{usageUnknown, inhOld}, {inhOld, usageUnknown}} {
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.InheritFix(ctx, pair[0], pair[1]) })
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("InheritFix(%s, %s) = %v, want %v", pair[0], pair[1], err, ErrNotFound)
			}
		}
	})
	broken := []struct {
		name   string
		inLane bool
		breakQ string
	}{
		{"tasks_update", true, `CREATE TRIGGER no_upd BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT, 'no'); END`},
		{"fix_causes", true, `DROP TABLE fix_causes`},
		{"fix_cause_write", true, `CREATE TRIGGER no_ins BEFORE INSERT ON fix_causes BEGIN SELECT RAISE(ABORT, 'no'); END`},
		{"suspect_tests", false, `DROP TABLE suspect_tests`},
		{"holds", false, `DROP TABLE holds`},
		{"duplicates", false, `CREATE TRIGGER no_dup BEFORE UPDATE OF duplicate_of ON tasks BEGIN SELECT RAISE(ABORT, 'no'); END`},
		{"priority", false, `CREATE TRIGGER no_prio BEFORE UPDATE OF priority ON tasks BEGIN SELECT RAISE(ABORT, 'no'); END`},
	}
	for _, b := range broken {
		t.Run("OA-63_a_broken_"+b.name+"_is_an_error", func(t *testing.T) {
			s, _ := newStore(t)
			seedInherit(t, s, b.inLane)
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				if _, err := tx.tx.ExecContext(ctx, b.breakQ); err != nil {
					return err
				}
				return tx.InheritFix(ctx, inhOld, inhRepl)
			})
			if err == nil {
				t.Errorf("InheritFix with %s broken = nil, want an error", b.name)
			}
		})
	}
}
