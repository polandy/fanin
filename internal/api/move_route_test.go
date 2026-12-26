package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func queuedTasks(t *testing.T, e *ownerEnv, project string, ids ...model.TaskID) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		for _, id := range ids {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: project, Title: string(id), Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		return nil
	})
}

func TestMoveTaskRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-55_move_after_reorders_the_queue_and_logs_task_moved", func(t *testing.T) {
		e := newOwnerEnv(t)
		queuedTasks(t, e, projAlpha, "t2", "t3")
		ack, err := e.c.MoveInQueue(ctx, "t2", string(model.PlaceAfter), "t3")
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != wire.StatusOK {
			t.Errorf("ack = %+v, want %s", ack, wire.StatusOK)
		}
		a, _ := e.st.Task(ctx, "t2")
		b, _ := e.st.Task(ctx, "t3")
		if a.Rank <= b.Rank {
			t.Errorf("t2 rank %d, want above t3's %d", a.Rank, b.Rank)
		}
		if evs := e.events(t, model.EventTaskMoved); len(evs) != 1 || evs[0].TaskID != "t2" {
			t.Errorf("task_moved events %+v, want one for t2", evs)
		}
	})
	for _, tc := range []struct {
		name         string
		id, place    string
		ref          string
		status       int
		code         string
		otherProject bool
	}{
		{"OA-55_a_running_task_is_a_conflict", "t1", "top", "", http.StatusConflict, wire.CodeConflict, false},
		{"OA-55_a_cross_project_move_is_a_conflict", "t2", "before", "t3", http.StatusConflict, wire.CodeConflict, true},
		{"OA-55_an_unknown_task_is_not_found", "nope", "top", "", http.StatusNotFound, wire.CodeNotFound, false},
		{"OA-55_an_unknown_placement_is_a_bad_request", "t2", "sideways", "", http.StatusBadRequest, wire.CodeBadRequest, false},
		{"OA-55_before_without_a_reference_is_a_bad_request", "t2", "before", "", http.StatusBadRequest, wire.CodeBadRequest, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newOwnerEnv(t)
			queuedTasks(t, e, projAlpha, "t2")
			if tc.otherProject {
				queuedTasks(t, e, "beta", "t3")
			} else {
				queuedTasks(t, e, projAlpha, "t3")
			}
			_, err := e.c.MoveInQueue(ctx, tc.id, tc.place, tc.ref)
			wantAPIError(t, err, tc.status, tc.code)
			if evs := e.events(t, model.EventTaskMoved); len(evs) != 0 {
				t.Errorf("task_moved events %+v, want none", evs)
			}
		})
	}
	t.Run("OA-55_a_move_across_the_fix_lane_edge_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		queuedTasks(t, e, projAlpha, "t2")
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "f1", Project: projAlpha, Title: titleFix, Shape: model.ShapePR, FixLane: true, OwnerTask: true})
		})
		_, err := e.c.MoveInQueue(ctx, "f1", string(model.PlaceBefore), "t2")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("OA-55_move_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		queuedTasks(t, e, projAlpha, "t2")
		_, err := client.New(e.url, "", nil).MoveInQueue(ctx, "t2", "top", "")
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
	})
	t.Run("OA-55_a_body_that_is_no_json_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		queuedTasks(t, e, projAlpha, "t2")
		if got := e.postRaw(t, "/api/v1/tasks/t2/move", "top"); got != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", got, http.StatusBadRequest)
		}
	})
}

func TestSnapshotQueue(t *testing.T) {
	mk := func(id string, prio model.Priority, after ...model.TaskID) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: model.TaskID(id), Project: projAlpha, Title: "title " + id,
				Shape: model.ShapePR, Priority: prio, After: after})
		}
	}
	queueOf := func(t *testing.T, e *env) []wire.QueueTask {
		t.Helper()
		for _, b := range snapshot(t, e).Board {
			if b.Project == projAlpha {
				return b.Queue
			}
		}
		t.Fatal("no board for alpha")
		return nil
	}
	t.Run("CH-42_the_board_lists_the_next_five_in_dispatch_order_with_the_wait_reason", func(t *testing.T) {
		e := newEnv(t)
		for _, fn := range []func(context.Context, *store.Tx) error{
			mk("q1", model.PriorityNormal), mk("q2", model.PriorityHigh), mk("q3", model.PriorityLow),
			mk("q4", model.PriorityNormal, "q1"), mk("q5", model.PriorityNormal), mk("q6", model.PriorityNormal),
			mk("q7", model.PriorityNormal),
		} {
			e.tx(t, fn)
		}
		var got []wire.QueueTask
		for _, q := range queueOf(t, e) {
			got = append(got, wire.QueueTask{ID: q.ID, Priority: q.Priority, Position: q.Position, Reason: q.Reason})
		}
		want := []wire.QueueTask{
			{ID: "q2", Priority: "high", Position: 1},
			{ID: "q1", Priority: string(model.PriorityNormal), Position: 2},
			{ID: "q4", Priority: string(model.PriorityNormal), Position: 3, Reason: "waits on q1"},
			{ID: "q5", Priority: string(model.PriorityNormal), Position: 4},
			{ID: "q6", Priority: string(model.PriorityNormal), Position: 5},
		}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("queue (-want +got):\n%s", d)
		}
	})
	t.Run("CH-42_the_board_order_puts_a_milestone_or_owner_task_ahead_of_a_better_ranked_normal_one", func(t *testing.T) {
		e := newEnv(t)
		e.tx(t, mk("q1", model.PriorityNormal))
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "q2", Project: projAlpha, Title: "owner", Shape: model.ShapePR,
				OwnerTask: true})
		})
		e.tx(t, mk("q3", model.PriorityNormal))
		var got []string
		for _, q := range queueOf(t, e) {
			got = append(got, q.ID)
		}
		if d := cmp.Diff([]string{"q2", "q1", "q3"}, got); d != "" {
			t.Errorf("queue ids (-want +got):\n%s", d)
		}
	})
	t.Run("CH-42_the_board_order_orders_fix_lane_tasks_by_their_lane_place", func(t *testing.T) {
		e := newEnv(t)
		for _, id := range []model.TaskID{"q2", "q3"} {
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "fix", Shape: model.ShapePR,
					FixLane: true, OwnerTask: true})
			})
		}
		e.tx(t, func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskRank(ctx, "q3", 1) })
		var got []string
		for _, q := range queueOf(t, e) {
			got = append(got, q.ID)
		}
		if d := cmp.Diff([]string{"q2", "q3"}, got); d != "" {
			t.Errorf("queue ids (-want +got):\n%s", d)
		}
	})
	t.Run("CH-42_a_low_task_closes_the_queue_and_carries_its_rank", func(t *testing.T) {
		e := newEnv(t)
		e.tx(t, mk("q1", model.PriorityLow))
		e.tx(t, mk("q2", model.PriorityNormal))
		q := queueOf(t, e)
		if len(q) != 2 || q[0].ID != "q2" || q[1].ID != "q1" || q[1].Priority != "low" || q[1].Rank != model.RankGap {
			t.Errorf("queue = %+v, want q2 then the low q1 at rank %d", q, model.RankGap)
		}
	})
}
