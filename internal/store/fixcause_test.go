package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const (
	testA     = "TestA"
	callEnter = "EnterFixLane"
)

func laneTask(id string) model.Task {
	t := task(id)
	t.OwnerTask, t.FixLane = true, true
	return t
}

func TestEnterFixLane(t *testing.T) {
	cause := model.FixCause{Tests: []string{testA}}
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

func TestDuplicateBookkeeping(t *testing.T) {
	cause := model.FixCause{Key: "k", Tests: []string{testA}, Files: []string{"a/a_test.go"}}
	s, _ := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, id := range []model.TaskID{"f1", "f2"} {
			if err := tx.CreateTask(ctx, laneTask(string(id))); err != nil {
				return err
			}
		}
		if err := tx.SetFixCause(ctx, "f1", cause); err != nil {
			return err
		}
		got, ok, err := tx.FixCause(ctx, "f1")
		if err != nil || !ok || got.Key != "k" || len(got.Tests) != 1 || len(got.Files) != 1 {
			t.Errorf("FixCause = %+v, %v, %v; want the stored cause", got, ok, err)
		}
		if _, ok, err := tx.FixCause(ctx, "f2"); err != nil || ok {
			t.Errorf("FixCause(none) = %v, %v; want absent", ok, err)
		}
		for _, id := range []model.TaskID{"d1", "d2"} {
			if err := tx.CreateTask(ctx, task(string(id))); err != nil {
				return err
			}
			if _, dup, err := tx.EnterFixLane(ctx, id, false, cause, false); err != nil || !dup {
				t.Errorf("EnterFixLane(%s) = dup %v, %v; want a duplicate", id, dup, err)
			}
		}
		ds, err := tx.Duplicates(ctx, "f1")
		if err != nil || len(ds) != 2 || ds[0].ID != "d1" {
			t.Errorf("Duplicates(f1) = %v, %v; want d1, d2", ds, err)
		}
		if err := tx.RepointDuplicates(ctx, "f1", "f2"); err != nil {
			return err
		}
		if ds, err = tx.Duplicates(ctx, "f2"); err != nil || len(ds) != 2 {
			t.Errorf("Duplicates(f2) = %v, %v; want both moved", ds, err)
		}
		if err := tx.ClearDuplicate(ctx, "d1"); err != nil {
			return err
		}
		if ds, err = tx.Duplicates(ctx, "f2"); err != nil || len(ds) != 1 || ds[0].ID != "d2" {
			t.Errorf("Duplicates(f2) = %v, %v; want only d2", ds, err)
		}
		return nil
	})
}

func TestEnterFixLaneEdges(t *testing.T) {
	cause := model.FixCause{Tests: []string{testA}}
	t.Run("CH-38_an_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, _, err := tx.EnterFixLane(ctx, "nope", true, cause, false)
			return err
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("EnterFixLane(unknown) = %v, want ErrNotFound", err)
		}
	})
	t.Run("CH-38_a_second_match_of_the_same_duplicate_logs_one_event", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, laneTask("f1")); err != nil {
				return err
			}
			if err := tx.SetFixCause(ctx, "f1", cause); err != nil {
				return err
			}
			if err := tx.CreateTask(ctx, task("d1")); err != nil {
				return err
			}
			for range 2 {
				if _, dup, err := tx.EnterFixLane(ctx, "d1", false, cause, false); err != nil || !dup {
					t.Errorf("EnterFixLane = dup %v, %v; want a duplicate", dup, err)
				}
			}
			return nil
		})
		n := 0
		for _, e := range eventTypes(t, s, "d1") {
			if e == model.EventFixDuplicate {
				n++
			}
		}
		if n != 1 {
			t.Errorf("fix_duplicate events = %d, want 1", n)
		}
	})
	t.Run("CH-38_a_corrupt_tests_column_is_reported", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, laneTask("f1")); err != nil {
				return err
			}
			if err := tx.SetFixCause(ctx, "f1", cause); err != nil {
				return err
			}
			_, err := tx.tx.ExecContext(ctx, `UPDATE fix_causes SET tests = 'x'`)
			return err
		})
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, _, err := tx.FixCause(ctx, "f1")
			return err
		})
		if err == nil {
			t.Error("FixCause = nil, want the corrupt tests reported")
		}
	})
}

func TestFixCauseStoreFailures(t *testing.T) {
	cause := model.FixCause{Tests: []string{testA}}
	type breakage struct {
		drop  string
		calls []string
	}
	for name, b := range map[string]breakage{
		"fix_causes": {`DROP TABLE fix_causes`, []string{"SetFixCause", "FixCause", callEnter}},
		"duplicate_of": {`ALTER TABLE tasks DROP COLUMN duplicate_of`,
			[]string{callEnter, "ClearDuplicate", "RepointDuplicates", "Duplicates"}},
	} {
		t.Run("CH-38_a_broken_"+name+"_is_an_error_everywhere", func(t *testing.T) {
			s, _ := newStore(t)
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				if err := tx.CreateTask(ctx, laneTask("f1")); err != nil {
					return err
				}
				return tx.CreateTask(ctx, task("d1"))
			})
			calls := map[string]func(context.Context, *Tx) error{
				"SetFixCause": func(ctx context.Context, tx *Tx) error { return tx.SetFixCause(ctx, "f1", cause) },
				"FixCause": func(ctx context.Context, tx *Tx) error {
					_, _, err := tx.FixCause(ctx, "f1")
					return err
				},
				callEnter: func(ctx context.Context, tx *Tx) error {
					_, _, err := tx.EnterFixLane(ctx, "d1", false, cause, true)
					return err
				},
				"ClearDuplicate":    func(ctx context.Context, tx *Tx) error { return tx.ClearDuplicate(ctx, "d1") },
				"RepointDuplicates": func(ctx context.Context, tx *Tx) error { return tx.RepointDuplicates(ctx, "f1", "d1") },
				"Duplicates": func(ctx context.Context, tx *Tx) error {
					_, err := tx.Duplicates(ctx, "f1")
					return err
				},
			}
			for _, call := range b.calls {
				f := calls[call]
				err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
					if _, err := tx.tx.ExecContext(ctx, b.drop); err != nil {
						return err
					}
					return f(ctx, tx)
				})
				if err == nil {
					t.Errorf("%s with %s broken = nil, want an error", call, name)
				}
			}
		})
	}
}
