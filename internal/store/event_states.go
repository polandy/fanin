package store

import (
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// checkEventStates refuses a task_state event without both known states and any other event with one.
func checkEventStates(ev model.Event) error {
	if ev.Type != model.EventTaskState {
		if ev.From != "" || ev.To != "" {
			return fmt.Errorf("%w: event %q carries the states %q -> %q; only %q does", ErrInvalid, ev.Type, ev.From,
				ev.To, model.EventTaskState)
		}
		return nil
	}
	for _, st := range []model.TaskState{ev.From, ev.To} {
		if _, err := model.ParseTaskState(string(st)); err != nil {
			return fmt.Errorf("%w: event %q of task %q needs its from and to state: %w", ErrInvalid, ev.Type,
				ev.TaskID, err)
		}
	}
	return nil
}
