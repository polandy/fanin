package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestSetPriority(t *testing.T) {
	t.Run("OA-20_a_queued_task_takes_the_new_priority", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		if err := e.svc.SetPriority(context.Background(), nextID, model.PriorityHigh); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID).Priority; got != model.PriorityHigh {
			t.Errorf("priority = %q, want %q", got, model.PriorityHigh)
		}
		want := []string{PriorityDetail + "normal -> high"}
		if d := cmp.Diff(want, e.events(t, model.EventTaskPrioritized)); d != "" {
			t.Errorf("task_prioritized events (-want +got):\n%s", d)
		}
	})
	for _, tc := range []struct {
		name     string
		states   []model.TaskState
		id       model.TaskID
		priority model.Priority
		want     error
	}{
		{"OA-20_a_running_task_is_refused", nil, taskID, model.PriorityHigh, ErrNotQueued},
		{"OA-20_a_done_task_is_refused", []model.TaskState{model.TaskGating, model.TaskPostMerge, model.TaskDone},
			taskID, model.PriorityHigh, ErrNotQueued},
		{"OA-20_an_unknown_priority_is_refused", nil, nextID, "urgent", ErrInvalidPriority},
		{"OA-20_an_empty_priority_is_refused", nil, nextID, "", ErrInvalidPriority},
		{"OA-20_an_unknown_task_is_not_found", nil, unknown, model.PriorityHigh, store.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.dependent(t)
			if len(tc.states) > 0 {
				e.to(t, "", tc.states...)
			}
			if err := e.svc.SetPriority(context.Background(), tc.id, tc.priority); !errors.Is(err, tc.want) {
				t.Errorf("SetPriority = %v, want %v", err, tc.want)
			}
			for _, id := range []model.TaskID{taskID, nextID} {
				if got := e.task(t, id).Priority; got != model.PriorityNormal {
					t.Errorf("%s priority = %q, want it unchanged", id, got)
				}
			}
			if got := e.events(t, model.EventTaskPrioritized); len(got) != 0 {
				t.Errorf("task_prioritized events %v, want none", got)
			}
		})
	}
}
