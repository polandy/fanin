package owner

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// laneTasks adds the lane tasks l1, l2, l3 of proj, the normal task q1 and the lane task b1 of beta.
func (e *env) laneTasks(t *testing.T) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		for _, tk := range []model.Task{
			{ID: "l1", Project: proj, FixLane: true, OwnerTask: true}, {ID: "b1", Project: "beta", FixLane: true, OwnerTask: true},
			{ID: "l2", Project: proj, FixLane: true, OwnerTask: true}, {ID: "l3", Project: proj, FixLane: true, OwnerTask: true},
			{ID: "q1", Project: proj},
		} {
			tk.Title, tk.Shape = string(tk.ID), model.ShapePR
			if err := tx.CreateTask(ctx, tk); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// laneOrder lists ids by their place in the lane.
func (e *env) laneOrder(t *testing.T, ids ...model.TaskID) []model.TaskID {
	t.Helper()
	slices.SortStableFunc(ids, func(a, b model.TaskID) int { return model.CompareLane(e.task(t, a), e.task(t, b)) })
	return ids
}

func (e *env) laneSeqs(t *testing.T) map[model.TaskID]int64 {
	t.Helper()
	seqs := map[model.TaskID]int64{}
	for _, id := range []model.TaskID{"l1", "l2", "l3", "q1", "b1"} {
		seqs[id] = e.task(t, id).FixLaneSeq
	}
	return seqs
}

func TestMoveLaneTask(t *testing.T) {
	for _, tc := range []struct {
		name  string
		id    model.TaskID
		place model.Placement
		ref   model.TaskID
		want  []model.TaskID
	}{
		{"OA-55_before_in_the_lane", "l3", model.PlaceBefore, "l2", []model.TaskID{"l1", "l3", "l2"}},
		{"OA-55_after_in_the_lane", "l1", model.PlaceAfter, "l2", []model.TaskID{"l2", "l1", "l3"}},
		{"OA-55_top_of_the_lane", "l3", model.PlaceTop, "", []model.TaskID{"l3", "l1", "l2"}},
		{"OA-55_bottom_of_the_lane", "l1", model.PlaceBottom, "", []model.TaskID{"l2", "l3", "l1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.laneTasks(t)
			before := e.laneSeqs(t)
			if err := e.svc.MoveTask(context.Background(), tc.id, tc.place, tc.ref); err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.want, e.laneOrder(t, "l1", "l2", "l3")); d != "" {
				t.Errorf("lane order (-want +got):\n%s", d)
			}
			after := e.laneSeqs(t)
			values := func(m map[model.TaskID]int64) []int64 {
				v := []int64{m["l1"], m["l2"], m["l3"]}
				slices.Sort(v)
				return v
			}
			if d := cmp.Diff(values(before), values(after)); d != "" {
				t.Errorf("sequence values (-want +got):\n%s", d)
			}
			if after["b1"] != before["b1"] || after["q1"] != 0 {
				t.Errorf("b1 = %d, q1 = %d, want %d and 0", after["b1"], after["q1"], before["b1"])
			}
		})
	}

	for _, tc := range []struct {
		name    string
		id, ref model.TaskID
	}{
		{"OA-55_a_lane_task_onto_a_normal_task_is_refused", "l2", "q1"},
		{"OA-55_a_normal_task_onto_a_lane_task_is_refused", "q1", "l1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.laneTasks(t)
			seqs, rank := e.laneSeqs(t), e.task(t, tc.id).Rank
			err := e.svc.MoveTask(context.Background(), tc.id, model.PlaceBefore, tc.ref)
			if !errors.Is(err, ErrMixedLane) || !errors.Is(err, store.ErrMixedLane) {
				t.Fatalf("MoveTask = %v, want ErrMixedLane", err)
			}
			for _, part := range []string{string(tc.id), string(tc.ref), "fix lane always runs before the normal queue"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q lacks %q", err, part)
				}
			}
			if d := cmp.Diff(seqs, e.laneSeqs(t)); d != "" {
				t.Errorf("sequences (-want +got):\n%s", d)
			}
			if got := e.task(t, tc.id).Rank; got != rank {
				t.Errorf("rank = %d, want the old %d", got, rank)
			}
			if got := e.events(t, model.EventTaskMoved); len(got) != 0 {
				t.Errorf("task_moved events %v, want none", got)
			}
		})
	}

	t.Run("OA-55_the_lane_order_survives_a_reopen", func(t *testing.T) {
		ctx := context.Background()
		path := filepath.Join(t.TempDir(), "fanin.db")
		open := func() *store.Store {
			st, err := store.Open(ctx, path, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
			if err != nil {
				t.Fatal(err)
			}
			return st
		}
		e := &env{st: open()}
		e.laneTasks(t)
		if err := New(e.st, &fakeDeliverer{}, nil).MoveTask(ctx, "l3", model.PlaceTop, ""); err != nil {
			t.Fatal(err)
		}
		if err := e.st.Close(); err != nil {
			t.Fatal(err)
		}
		e.st = open()
		t.Cleanup(func() {
			if err := e.st.Close(); err != nil {
				t.Error(err)
			}
		})
		if d := cmp.Diff([]model.TaskID{"l3", "l1", "l2"}, e.laneOrder(t, "l1", "l2", "l3")); d != "" {
			t.Errorf("lane order (-want +got):\n%s", d)
		}
	})

	t.Run("OA-61_the_undo_of_a_batch_restores_the_lane_order", func(t *testing.T) {
		ctx := context.Background()
		e := newEnv(t)
		e.laneTasks(t)
		// q1 ranks between l1 and l2, so a rank neighbour of l2 is not a lane task.
		if err := e.svc.MoveTask(ctx, "q1", model.PlaceTop, ""); err != nil {
			t.Fatal(err)
		}
		seqs := e.laneSeqs(t)
		res, err := e.svc.QueueBatch(ctx, proj, model.QueueBatch{Ops: []model.QueueOp{
			{Task: "l2", Place: model.PlaceTop}, {Task: "l1", Place: model.PlaceBottom},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.QueueBatch(ctx, proj, res.Undo); err != nil {
			t.Fatalf("undo %v: %v", res.Undo.Ops, err)
		}
		if d := cmp.Diff(seqs, e.laneSeqs(t)); d != "" {
			t.Errorf("sequences after the undo (-want +got):\n%s", d)
		}
	})
}
