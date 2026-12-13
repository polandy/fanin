package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

func TestQueueBatchRoute(t *testing.T) {
	ctx := context.Background()
	chain := wire.QueueBatchRequest{Ops: []wire.QueueOp{{Task: "t4", Place: string(model.PlaceTop)}, {Task: "t3", Place: string(model.PlaceAfter), Ref: "t4"},
		{Task: "t2", Priority: string(model.PriorityHigh)}}}

	t.Run("OA-60_a_batch_applies_and_its_undo_restores", func(t *testing.T) {
		e := newOwnerEnv(t)
		queuedTasks(t, e, projAlpha, "t2", "t3", "t4")
		res, err := e.c.QueueBatch(ctx, projAlpha, chain)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != wire.StatusOK || res.Revision == 0 || res.Undo.Revision != res.Revision || len(res.Undo.Ops) == 0 {
			t.Fatalf("result = %+v, want ok, a revision and an undo guarded by it", res)
		}
		a, _ := e.st.Task(ctx, "t4")
		b, _ := e.st.Task(ctx, "t2")
		if a.Rank >= b.Rank || b.Priority != model.PriorityHigh {
			t.Errorf("t4 rank %d, t2 rank %d priority %s; want t4 first and t2 high", a.Rank, b.Rank, b.Priority)
		}
		if _, err := e.c.QueueBatch(ctx, projAlpha, res.Undo); err != nil {
			t.Fatalf("undo: %v", err)
		}
		if b, _ := e.st.Task(ctx, "t2"); b.Priority != model.PriorityNormal {
			t.Errorf("t2 priority after undo %s, want normal", b.Priority)
		}
	})

	t.Run("OA-60_a_stale_undo_is_409_stale", func(t *testing.T) {
		e := newOwnerEnv(t)
		queuedTasks(t, e, projAlpha, "t2", "t3", "t4")
		res, err := e.c.QueueBatch(ctx, projAlpha, chain)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.c.MoveInQueue(ctx, "t3", string(model.PlaceTop), ""); err != nil {
			t.Fatal(err)
		}
		_, err = e.c.QueueBatch(ctx, projAlpha, res.Undo)
		wantAPIError(t, err, http.StatusConflict, wire.CodeStale)
	})

	for _, tc := range []struct {
		name    string
		project string
		req     wire.QueueBatchRequest
		status  int
		code    string
	}{
		{"OA-60_an_empty_batch_is_a_bad_request", projAlpha, wire.QueueBatchRequest{}, http.StatusBadRequest, wire.CodeBadRequest},
		{"OA-60_a_running_task_is_a_conflict", projAlpha, wire.QueueBatchRequest{Ops: []wire.QueueOp{{Task: "t1", Place: string(model.PlaceTop)}}},
			http.StatusConflict, wire.CodeConflict},
		{"OA-60_an_unknown_project_is_not_found", "nobody", chain, http.StatusNotFound, wire.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newOwnerEnv(t)
			queuedTasks(t, e, projAlpha, "t2", "t3", "t4")
			_, err := e.c.QueueBatch(ctx, tc.project, tc.req)
			wantAPIError(t, err, tc.status, tc.code)
			if evs := e.events(t, model.EventTaskMoved); len(evs) != 0 {
				t.Errorf("task_moved events %+v, want none", evs)
			}
		})
	}

	t.Run("OA-60_a_batch_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		queuedTasks(t, e, projAlpha, "t2")
		_, err := client.New(e.url, "", nil).QueueBatch(ctx, projAlpha, chain)
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
	})

	t.Run("OA-60_a_body_that_is_no_json_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		if got := e.postRaw(t, "/api/v1/projects/"+projAlpha+"/queue/batch", "nojson"); got != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", got, http.StatusBadRequest)
		}
	})
}
