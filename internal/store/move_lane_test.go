package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// laneStore holds the lane tasks t1, t2, t3 (sequences 1 to 3) and the normal task q1.
func laneStore(t *testing.T) *Store {
	t.Helper()
	s, _ := newStore(t)
	createTasks(t, s, "t1", "t2", "t3", "q1")
	for i, id := range []model.TaskID{"t1", "t2", "t3"} {
		if _, err := s.db.ExecContext(context.Background(), `UPDATE tasks SET fix_lane_seq = ? WHERE id = ?`,
			i+1, string(id)); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func laneState(t *testing.T, s *Store) (order []model.TaskID, revision int64) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
		if order, err = tx.LaneOrder(ctx, project); err != nil {
			return err
		}
		revision, err = tx.QueueRevision(ctx, project)
		return err
	})
	return order, revision
}

func TestMoveLaneOrder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		id    model.TaskID
		place model.Placement
		ref   model.TaskID
		want  []model.TaskID
		bumps bool
	}{
		{"OA-55_before", "t3", model.PlaceBefore, "t1", []model.TaskID{"t3", "t1", "t2"}, true},
		{"OA-55_after", "t1", model.PlaceAfter, "t3", []model.TaskID{"t2", "t3", "t1"}, true},
		{"OA-55_top", "t2", model.PlaceTop, "", []model.TaskID{"t2", "t1", "t3"}, true},
		{"OA-55_bottom", "t2", model.PlaceBottom, "", []model.TaskID{"t1", "t3", "t2"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := laneStore(t)
			_, before := laneState(t, s)
			if err := move(t, s, tc.id, tc.place, tc.ref); err != nil {
				t.Fatal(err)
			}
			order, after := laneState(t, s)
			if d := cmp.Diff(tc.want, order); d != "" {
				t.Errorf("lane order (-want +got):\n%s", d)
			}
			if (after > before) != tc.bumps {
				t.Errorf("queue revision %d after %d, want a bump: %v", after, before, tc.bumps)
			}
		})
	}

	t.Run("OA-55_a_move_across_the_lane_edge_is_refused", func(t *testing.T) {
		s := laneStore(t)
		for name, err := range map[string]error{
			"lane onto normal": move(t, s, "t1", model.PlaceBefore, "q1"),
			"normal onto lane": move(t, s, "q1", model.PlaceAfter, "t1"),
		} {
			if !errors.Is(err, ErrMixedLane) {
				t.Errorf("%s: %v, want ErrMixedLane", name, err)
			}
		}
		order, _ := laneState(t, s)
		if d := cmp.Diff([]model.TaskID{"t1", "t2", "t3"}, order); d != "" {
			t.Errorf("lane order (-want +got):\n%s", d)
		}
	})

	t.Run("OA-55_a_lane_task_that_no_longer_waits_is_invalid", func(t *testing.T) {
		s := laneStore(t)
		if _, err := s.db.ExecContext(context.Background(), `UPDATE tasks SET state = ? WHERE id = 't1'`,
			string(model.TaskRunning)); err != nil {
			t.Fatal(err)
		}
		for name, err := range map[string]error{
			"as reference": move(t, s, "t2", model.PlaceBefore, "t1"),
			"as moved":     move(t, s, "t1", model.PlaceTop, ""),
		} {
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: %v, want ErrInvalid", name, err)
			}
		}
		order, _ := laneState(t, s)
		if d := cmp.Diff([]model.TaskID{"t2", "t3"}, order); d != "" {
			t.Errorf("lane order (-want +got):\n%s", d)
		}
	})

	t.Run("OA-61_a_rank_only_place_crosses_the_lane_edge_and_leaves_the_lane", func(t *testing.T) {
		s := laneStore(t)
		if err := move(t, s, "q1", model.PlaceRankAfter, "t1"); err != nil {
			t.Fatal(err)
		}
		if err := move(t, s, "t3", model.PlaceRankTop, ""); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]model.TaskID{"t3", "t1", "q1", "t2"}, queueIDs(t, s)); d != "" {
			t.Errorf("rank order (-want +got):\n%s", d)
		}
		order, _ := laneState(t, s)
		if d := cmp.Diff([]model.TaskID{"t1", "t2", "t3"}, order); d != "" {
			t.Errorf("lane order (-want +got):\n%s", d)
		}
		if err := move(t, s, "q1", model.PlaceRankAfter, "nope"); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown reference: %v, want ErrNotFound", err)
		}
	})
}
