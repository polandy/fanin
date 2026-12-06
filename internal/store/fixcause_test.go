package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func laneTask(id string) model.Task {
	t := task(id)
	t.OwnerTask, t.FixLane = true, true
	return t
}

func TestEnterFixLane(t *testing.T) {
	cause := model.FixCause{Tests: []string{"TestA"}}
	t.Run("CH-38_a_match_marks_the_duplicate_and_keeps_it_out_of_ready", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, laneTask("f1")); err != nil {
				return err
			}
			if err := tx.SetFixCause(ctx, "f1", cause); err != nil {
				return err
			}
			o := task("a2")
			o.OwnerTask = true
			if err := tx.CreateTask(ctx, o); err != nil {
				return err
			}
			m, dup, err := tx.EnterFixLane(ctx, "a2", true, cause, false)
			if err != nil || !dup || m.Task != "f1" {
				t.Errorf("EnterFixLane = %+v, %v, %v; want a duplicate of f1", m, dup, err)
			}
			return nil
		})
		a2, err := s.Task(context.Background(), "a2")
		if err != nil {
			t.Fatal(err)
		}
		if a2.DuplicateOf != "f1" || a2.FixLane {
			t.Errorf("a2 = duplicate_of %q fix_lane %v, want f1 and no lane", a2.DuplicateOf, a2.FixLane)
		}
		ready, err := s.Ready(context.Background(), project)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range ready {
			if r.ID == "a2" {
				t.Errorf("Ready lists the duplicate a2")
			}
		}
		if got := eventTypes(t, s, "a2"); got[len(got)-1] != model.EventFixDuplicate {
			t.Errorf("events of a2 = %v, want a final fix_duplicate", got)
		}
	})
	t.Run("CH-38_force_enters_despite_the_match", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, laneTask("f1")); err != nil {
				return err
			}
			if err := tx.SetFixCause(ctx, "f1", cause); err != nil {
				return err
			}
			o := task("a2")
			o.OwnerTask = true
			if err := tx.CreateTask(ctx, o); err != nil {
				return err
			}
			if _, dup, err := tx.EnterFixLane(ctx, "a2", true, cause, true); err != nil || dup {
				t.Errorf("EnterFixLane(force) = dup %v, %v; want the lane", dup, err)
			}
			return nil
		})
	})
	t.Run("CH-38_an_unreadable_cause_is_an_error_not_a_verdict", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, laneTask("f1")); err != nil {
				return err
			}
			if err := tx.SetFixCause(ctx, "f1", cause); err != nil {
				return err
			}
			if _, err := tx.tx.ExecContext(ctx, `UPDATE fix_causes SET files = 'x'`); err != nil {
				return err
			}
			o := task("a2")
			o.OwnerTask = true
			return tx.CreateTask(ctx, o)
		})
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, _, err := tx.EnterFixLane(ctx, "a2", true, cause, false)
			return err
		})
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("EnterFixLane = %v, want the corrupt cause reported", err)
		}
		a2, _ := s.Task(context.Background(), "a2")
		if a2.DuplicateOf != "" {
			t.Errorf("a2 duplicate_of = %q, want none", a2.DuplicateOf)
		}
	})
}
