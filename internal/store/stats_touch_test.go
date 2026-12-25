package store

import (
	"context"
	"errors"
	"testing"
	"time"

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
	t.Run("SF-98_facts_of_version_8_are_rebuilt", func(t *testing.T) {
		s := statsRig(t)
		touch(t, s, model.EventTaskEdited)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE stats_state SET facts_version = 8;
			UPDATE task_facts SET owner_touches = 9, facts_version = 8`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		tf, _ := factsOf(t, s)
		if tf.Version != model.FactsVersion || tf.OwnerTouches == 9 {
			t.Errorf("version %d, touches %d; want rebuilt at %d", tf.Version, tf.OwnerTouches, model.FactsVersion)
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

// TestTouchActorsSF73 covers SF-73 in the store: the actor kinds are kept by an update, a rebuild and a prune.
func TestTouchActorsSF73(t *testing.T) {
	ctx := context.Background()
	touch := func(t *testing.T, s *Store, actor string, typ model.EventType) {
		t.Helper()
		err := s.Transition(model.WithActor(ctx, actor), func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: project, TaskID: "t1"})
			return err
		})
		if err != nil {
			t.Fatalf("append %s: %v", typ, err)
		}
	}
	update := func(t *testing.T, s *Store) {
		t.Helper()
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("SF-73_rebuild_equals_update", func(t *testing.T) {
		s, clk := statsRigClock(t)
		for _, actor := range []string{model.ActorOwner, model.ActorConfirm, model.ActorQueue, "person-a"} {
			clk.Advance(time1m)
			touch(t, s, actor, model.EventOwnerGo)
			update(t, s)
		}
		updated, updatedRuns := factsOf(t, s)
		want := map[string]int{model.ActorKindOwnerKey: 1, model.ActorKindConfirm: 1, model.ActorKindQueue: 1,
			model.ActorKindPerson: 1}
		if d := cmp.Diff(want, updated.TouchActors); d != "" {
			t.Fatalf("actors after the updates (-want +got):\n%s", d)
		}
		if _, err := s.RebuildStats(ctx); err != nil {
			t.Fatal(err)
		}
		rebuilt, rebuiltRuns := factsOf(t, s)
		if d := cmp.Diff(updated, rebuilt); d != "" {
			t.Errorf("task facts differ (-update +rebuild):\n%s", d)
		}
		if d := cmp.Diff(updatedRuns, rebuiltRuns); d != "" {
			t.Errorf("run facts differ (-update +rebuild):\n%s", d)
		}
	})
	t.Run("SF-73_pruned_task_keeps_its_counts", func(t *testing.T) {
		s := statsRig(t)
		touch(t, s, model.ActorOwner, model.EventOwnerGo)
		update(t, s)
		// the row as a version 7 derivation left it
		if _, err := s.db.ExecContext(ctx, `UPDATE task_facts SET touch_actors = '{}'`); err != nil {
			t.Fatal(err)
		}
		before, _ := factsOf(t, s)
		end := before.FinishedAt.Add(time.Hour)
		if got := mustPrune(t, s, EventPrune{Before: end, DaemonBefore: end, Tasks: EventPruneTasks,
			Daemon: EventPruneDaemon}); got.Tasks != 1 {
			t.Fatalf("pruned = %+v, want 1 task", got)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE stats_state SET facts_version = 0 WHERE id = 1`); err != nil {
			t.Fatal(err)
		}
		update(t, s)
		after, _ := factsOf(t, s)
		if after.OwnerTouches != 1 || after.TouchActors != nil {
			t.Errorf("touches/actors = %d/%v, want 1/nil", after.OwnerTouches, after.TouchActors)
		}
		if d := cmp.Diff(before, after); d != "" {
			t.Errorf("facts of a pruned task changed (-before +after):\n%s", d)
		}
	})
	t.Run("SF-73_unreadable_touch_actors_is_an_error", func(t *testing.T) {
		s := statsRig(t)
		update(t, s)
		if _, err := s.db.ExecContext(ctx, `UPDATE task_facts SET touch_actors = 'not json'`); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.TaskFacts(ctx, "t1"); !errors.Is(err, ErrCorrupt) {
			t.Errorf("TaskFacts = %v, want ErrCorrupt", err)
		}
	})
}
