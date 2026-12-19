package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// errNoLane is the refusal of laneUI for any lane but ui.
var errNoLane = errors.New("lane is no lane of alpha; use ui")

// laneUI is a lane check that knows only the lane ui.
func laneUI(_, lane string) error {
	if lane != "ui" {
		return errNoLane
	}
	return nil
}

// see SCENARIOS CH-66: POST /api/v1/tasks/{id}/lane re-tags a queued task.
func TestSetLaneRoute(t *testing.T) {
	ctx := context.Background()
	env := func(t *testing.T) *ownerEnv {
		e := newOwnerEnv(t)
		e.svc.SetLaneCheck(laneUI)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: titleFix, Shape: model.ShapePR})
		})
		return e
	}
	t.Run("CH-66_lane_ui_on_a_queued_task", func(t *testing.T) {
		e := env(t)
		ack, err := e.c.SetLane(ctx, "t2", "ui")
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != wire.StatusOK || ack.Detail != detailLane+"ui" {
			t.Errorf("ack = %+v, want %s %q", ack, wire.StatusOK, detailLane+"ui")
		}
		if task, err := e.st.Task(ctx, "t2"); err != nil || task.Lane != "ui" {
			t.Errorf("t2 lane = %q %v, want ui", task.Lane, err)
		}
	})
	t.Run("CH-66_lane_on_a_running_task_is_a_conflict", func(t *testing.T) {
		_, err := env(t).c.SetLane(ctx, "t1", "ui")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("CH-66_unknown_lane_is_a_bad_request", func(t *testing.T) {
		_, err := env(t).c.SetLane(ctx, "t2", "web")
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("CH-66_lane_of_an_unknown_task", func(t *testing.T) {
		_, err := env(t).c.SetLane(ctx, "nope", "ui")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("CH-66_lane_needs_the_owner_token", func(t *testing.T) {
		_, err := client.New(env(t).url, "", nil).SetLane(ctx, "t2", "ui")
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
	})
	t.Run("CH-66_lane_with_a_body_that_is_no_json_is_a_bad_request", func(t *testing.T) {
		e := env(t)
		if got := e.postRaw(t, "/api/v1/tasks/t2/lane", "ui"); got != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", got, http.StatusBadRequest)
		}
	})
}

// see SCENARIOS CH-68: the queue view carries each entry's lane.
func TestQueueDTOLane(t *testing.T) {
	got := queueDTO(model.ProjectQueue{Project: projAlpha, Entries: []model.QueueEntry{
		{Task: model.Task{ID: "a1", Lane: "ui"}, Position: 1}, {Task: model.Task{ID: "a2"}, Position: 2}}})
	if len(got.Entries) != 2 || got.Entries[0].Lane != "ui" || got.Entries[1].Lane != "" {
		t.Errorf("entries = %+v, want a1 in ui and a2 without a lane", got.Entries)
	}
}
