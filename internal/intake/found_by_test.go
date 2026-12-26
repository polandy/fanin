package intake

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// fixText is the task text of the found_by fixtures.
const fixText = "fix the login"

// see SCENARIOS SF-100, SF-101: intake stores found_by and refuses an unknown value naming the six.
func TestFoundBySF100(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-100_a_task_added_with_found_by_acceptance_stores_it", func(t *testing.T) {
		svc, st := newService(t)
		got, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: fixText, FoundBy: model.FoundByAcceptance})
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		read, err := st.Task(ctx, got.ID)
		if err != nil || read.FoundBy != model.FoundByAcceptance {
			t.Errorf("Task = %+v, %v; want found_by %s", read, err, model.FoundByAcceptance)
		}
	})
	t.Run("SF-100_found_by_with_fix_for_joins_the_lane_and_keeps_it", func(t *testing.T) {
		svc, st := newService(t)
		target, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "red pr of the gate"})
		if err != nil {
			t.Fatal(err)
		}
		fix, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: fixText, FixFor: string(target.ID),
			FoundBy: model.FoundByProduction})
		if err != nil || !fix.FixLane {
			t.Fatalf("fix = %+v, %v; want a lane task", fix, err)
		}
		if read, err := st.Task(ctx, fix.ID); err != nil || read.FoundBy != model.FoundByProduction {
			t.Errorf("Task = %+v, %v; want found_by %s", read, err, model.FoundByProduction)
		}
	})
	t.Run("SF-101_an_unknown_value_is_refused_and_the_message_lists_the_six", func(t *testing.T) {
		svc, st := newService(t)
		_, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: fixText, FoundBy: "qa"})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v; want ErrInvalid", err)
		}
		for _, v := range model.AllFoundBy {
			if !strings.Contains(err.Error(), string(v)) {
				t.Errorf("err %q does not name %s", err, v)
			}
		}
		if got := openTasks(t, st); len(got) != 0 {
			t.Errorf("tasks = %v; want none queued", got)
		}
	})
}
