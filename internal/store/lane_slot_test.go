package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// occupants reads the fix lane's occupants of the test project.
func occupants(t *testing.T, s *Store) []model.TaskID {
	t.Helper()
	ids, err := s.LaneOccupants(context.Background(), project, model.LaneFix)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// see SCENARIOS FX-4
func TestLaneSlots(t *testing.T) {
	t.Run("FX-4_a_slot_is_taken_once_and_read_in_id_order", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "f2", "f1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, id := range []model.TaskID{"f2", "f1", "f2"} {
				if err := tx.TakeLaneSlot(ctx, project, model.LaneFix, id); err != nil {
					return err
				}
			}
			return nil
		})
		if diff := cmp.Diff([]model.TaskID{"f1", "f2"}, occupants(t, s)); diff != "" {
			t.Errorf("occupants mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("FX-4_parking_releases_the_slot_in_the_state_change", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "f1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.TakeLaneSlot(ctx, project, model.LaneFix, "f1"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "f1", model.TaskRunning, "")
		})
		if got := occupants(t, s); len(got) != 1 {
			t.Fatalf("occupants = %v, want f1 while it runs", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "f1", model.TaskNeedsOwner, "")
		})
		if got := occupants(t, s); len(got) != 0 {
			t.Errorf("occupants = %v, want none after needs_owner", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "f1", model.TaskQueued, "")
		})
		if got := occupants(t, s); len(got) != 0 {
			t.Errorf("occupants = %v, want none: a resume takes no slot", got)
		}
	})

	t.Run("FX-4_release_reports_whether_a_slot_was_held", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "f1")
		var first, second bool
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.TakeLaneSlot(ctx, project, model.LaneFix, "f1"); err != nil {
				return err
			}
			var err error
			if first, err = tx.ReleaseLaneSlot(ctx, "f1"); err != nil {
				return err
			}
			second, err = tx.ReleaseLaneSlot(ctx, "f1")
			return err
		})
		if !first || second {
			t.Errorf("release = %v then %v, want true then false", first, second)
		}
	})

	t.Run("FX-4_an_unnamed_slot_is_invalid", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.TakeLaneSlot(ctx, project, "", "f1")
		})
		if err == nil {
			t.Error("TakeLaneSlot without a lane = nil, want ErrInvalid")
		}
	})

	t.Run("FX-4_occupants_by_project_group_the_lane", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "f1", "f2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.TakeLaneSlot(ctx, project, model.LaneFix, "f2"); err != nil {
				return err
			}
			if err := tx.TakeLaneSlot(ctx, "beta", model.LaneFix, "f1"); err != nil {
				return err
			}
			return tx.TakeLaneSlot(ctx, project, "other", "x1")
		})
		got, err := s.LaneOccupantsByProject(context.Background(), model.LaneFix)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string][]model.TaskID{project: {"f2"}, "beta": {"f1"}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("occupants by project mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("FX-4_an_unreadable_slot_table_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "f1")
		if _, err := s.db.Exec(`DROP TABLE lane_slots`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LaneOccupants(context.Background(), project, model.LaneFix); err == nil {
			t.Error("LaneOccupants = nil, want the read error")
		}
		if _, err := s.LaneOccupantsByProject(context.Background(), model.LaneFix); err == nil {
			t.Error("LaneOccupantsByProject = nil, want the read error")
		}
		if err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.TakeLaneSlot(ctx, project, model.LaneFix, "f1")
		}); err == nil {
			t.Error("TakeLaneSlot = nil, want the write error")
		}
		if err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "f1", model.TaskPaused, "")
		}); err == nil {
			t.Error("SetTaskState paused = nil, want the release error")
		}
	})
}
