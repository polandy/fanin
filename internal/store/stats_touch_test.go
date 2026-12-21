package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestOwnerTouchFactsSF59 covers SF-59 in the store: the touch columns survive a write and a read, an
// update equals a rebuild, and an unreadable event row is an error, never a zero.
func TestOwnerTouchFactsSF59(t *testing.T) {
	ctx := context.Background()
	owner := model.WithActor(ctx, model.ActorOwner)
	touch := func(t *testing.T, s *Store, typ model.EventType) {
		t.Helper()
		err := s.Transition(owner, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: project, TaskID: "t1"})
			return err
		})
		if err != nil {
			t.Fatalf("append %s: %v", typ, err)
		}
	}
	t.Run("SF-59_touches_are_stored_and_update_equals_rebuild", func(t *testing.T) {
		s := statsRig(t)
		touch(t, s, model.EventOwnerGo)
		touch(t, s, model.EventTaskPrioritized)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		updated, _ := factsOf(t, s)
		want := map[string]int{string(model.TouchGo): 1}
		if updated.OwnerTouches != 1 || updated.OwnerSteers != 1 ||
			cmp.Diff(want, updated.TouchCauses) != "" || cmp.Diff(want, updated.TouchKinds) != "" {
			t.Fatalf("facts = %d touches, %d steers, %v, %v; want 1, 1, %v", updated.OwnerTouches, updated.OwnerSteers,
				updated.TouchCauses, updated.TouchKinds, want)
		}
		if _, err := s.RebuildStats(ctx); err != nil {
			t.Fatal(err)
		}
		rebuilt, _ := factsOf(t, s)
		if d := cmp.Diff(updated, rebuilt); d != "" {
			t.Errorf("rebuild differs from update (-update +rebuild):\n%s", d)
		}
	})
	t.Run("SF-59_a_task_without_touch_reads_back_as_none", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		tf, _ := factsOf(t, s)
		if tf.OwnerTouches != 0 || tf.TouchCauses != nil || tf.TouchKinds != nil || !tf.TouchFree() {
			t.Errorf("facts = %+v, want touch-free", tf)
		}
	})
	t.Run("SF-59_an_unreadable_answer_row_is_an_error", func(t *testing.T) {
		s := statsRig(t)
		rawEvent(t, s, model.EventQuestionAnswered, project, "t1", 1, "", "", `{"nope":"x"}`)
		if _, err := s.UpdateStats(ctx); !errors.Is(err, ErrCorrupt) {
			t.Errorf("UpdateStats = %v, want ErrCorrupt", err)
		}
	})
	for _, col := range []string{"touch_causes", "touch_kinds"} {
		t.Run("SF-59_a_corrupt_"+col+"_is_an_error", func(t *testing.T) {
			s := statsRig(t)
			if _, err := s.UpdateStats(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE task_facts SET `+col+` = 'not json'`); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.TaskFacts(ctx, "t1"); !errors.Is(err, ErrCorrupt) {
				t.Errorf("TaskFacts = %v, want ErrCorrupt", err)
			}
		})
	}
}
