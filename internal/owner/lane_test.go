package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// lanesOf is a lane check of a project with the lanes ui and backend.
func lanesOf(_, lane string) error {
	if !slices.Contains([]string{"ui", laneBackend}, lane) {
		return fmt.Errorf("lane %q is no lane; use one of ui, backend", lane)
	}
	return nil
}

// see SCENARIOS CH-66: fanin task lane re-tags a queued task into a lane of its project.
func TestSetLane(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-66_a_queued_task_takes_the_new_lane", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.svc.SetLaneCheck(lanesOf)
		for _, lane := range []string{"ui", laneBackend} {
			if err := e.svc.SetLane(ctx, nextID, lane); err != nil {
				t.Fatal(err)
			}
		}
		if got := e.task(t, nextID).Lane; got != laneBackend {
			t.Errorf("lane = %q, want backend", got)
		}
		want := []string{model.EditDetail + "lane none -> ui", model.EditDetail + "lane ui -> backend"}
		if d := cmp.Diff(want, e.events(t, model.EventTaskEdited)); d != "" {
			t.Errorf("task_edited events (-want +got):\n%s", d)
		}
	})
	for _, tc := range []struct {
		name   string
		states []model.TaskState
		id     model.TaskID
		lane   string
		check  LaneCheck
		want   error
	}{
		{"CH-66_a_running_task_is_refused", nil, taskID, "ui", lanesOf, ErrNotQueued},
		{"CH-66_an_unknown_lane_is_refused", nil, nextID, "web", lanesOf, ErrInvalidLane},
		{"CH-66_without_a_lane_check_every_lane_is_refused", nil, nextID, "ui", nil, ErrInvalidLane},
		{"CH-66_an_unknown_task_is_not_found", nil, unknown, "ui", lanesOf, store.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.dependent(t)
			e.svc.SetLaneCheck(tc.check)
			if err := e.svc.SetLane(ctx, tc.id, tc.lane); !errors.Is(err, tc.want) {
				t.Errorf("SetLane = %v, want %v", err, tc.want)
			}
			if got := e.task(t, nextID).Lane; got != "" {
				t.Errorf("lane = %q, want it unchanged", got)
			}
			if got := e.events(t, model.EventTaskEdited); len(got) != 0 {
				t.Errorf("task_edited events %v, want none", got)
			}
		})
	}
}

// laneBackend is the second lane of the lane tests.
const laneBackend = "backend"
