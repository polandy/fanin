package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const holdReason = "base red"

func TestSetHoldFixRepointsParked(t *testing.T) {
	t.Run("GH-73_a_new_fix_task_renames_the_parked_message_and_takes_over_the_waits", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, fixTask, "fix2", "w1", "w2")
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, Reason: holdReason, FixTask: fixTask})
		key := model.HoldCheckKey + "build"
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.AddSuspectWait(ctx, project, key, "w2"); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "w2", model.TaskPaused, "paused by hand"); err != nil {
				return err
			}
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: project, Test: key, TaskID: "w1",
				FixTask: fixTask}); err != nil {
				return err
			}
			if err := tx.AddSuspectWait(ctx, project, key, "w1"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "w1", model.TaskPaused,
				"parked on ci hold "+id+" until fix "+fixTask+" merges or the base is green: red only on build")
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetHoldFix(ctx, id, "fix2") })
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			ev, err := tx.LastTaskEvent(ctx, "w1", model.EventTaskState)
			if err != nil || !strings.Contains(ev.Detail, "until fix fix2 merges") {
				t.Errorf("parked detail = %q (%v), want it to name fix2", ev.Detail, err)
			}
			fixed, err := tx.FixedSuspects(ctx, project, "fix2")
			if err != nil || len(fixed) != 1 || fixed[0] != key {
				t.Errorf("suspects fixed by fix2 = %v (%v), want %s", fixed, err, key)
			}
			return nil
		})
	})

	t.Run("GH-73_a_waiter_that_moved_on_keeps_its_message_and_the_same_fix_task_changes_nothing", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, fixTask, "fix2", "w1")
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, Reason: holdReason, FixTask: fixTask})
		key := model.HoldCheckKey + "build"
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: project, Test: key, TaskID: "w1",
				FixTask: fixTask}); err != nil {
				return err
			}
			if err := tx.AddSuspectWait(ctx, project, key, "w1"); err != nil {
				return err
			}
			waits, err := tx.SuspectWaitsOf(ctx, "w1")
			if err != nil || len(waits) != 1 {
				t.Errorf("SuspectWaitsOf = %v (%v), want one", waits, err)
			}
			return tx.SetTaskState(ctx, "w1", model.TaskRunning, "went on")
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetHoldFix(ctx, id, fixTask) })
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetHoldFix(ctx, id, "fix2") })
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			ev, err := tx.LastTaskEvent(ctx, "w1", model.EventTaskState)
			if err != nil || ev.Detail != "went on" {
				t.Errorf("detail = %q (%v), want it untouched", ev.Detail, err)
			}
			return nil
		})
	})
	t.Run("GH-73_an_unreadable_parked_message_fails_the_fix_change", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, fixTask, "fix2", "w1")
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, Reason: holdReason, FixTask: fixTask})
		key := model.HoldCheckKey + "build"
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: project, Test: key, TaskID: "w1",
				FixTask: fixTask}); err != nil {
				return err
			}
			if err := tx.AddSuspectWait(ctx, project, key, "w1"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "w1", model.TaskPaused, "parked")
		})
		if _, err := s.db.ExecContext(context.Background(),
			`UPDATE events SET attrs = 'not json' WHERE task_id = 'w1'
			AND type_id = (SELECT id FROM event_types WHERE name = ?)`, string(model.EventTaskState)); err != nil {
			t.Fatal(err)
		}
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.SetHoldFix(ctx, id, "fix2")
		})
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("SetHoldFix = %v, want the read error", err)
		}
	})
}
