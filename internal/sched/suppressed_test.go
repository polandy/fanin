package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/eventrate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// TestSuppressedAlarmSQ23: see SCENARIOS SQ-23. An event_suppressed raises the event-rate alarm of the dropped type,
// with the same dedup key and state as the event-rate watcher.
func TestSuppressedAlarmSQ23(t *testing.T) {
	h := newHarness(t, testConfig())
	h.start()
	h.addTask(model.Task{ID: "a1", State: model.TaskDone})
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for range model.ObservationEventLimit + 3 {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPermissionApproved, Project: projAlpha,
				TaskID: "a1", Detail: "Bash: ls"}); err != nil {
				return err
			}
		}
		return nil
	})
	h.until(h.hasEvent("a1", model.EventNotified))
	var got []notify.Note
	for _, n := range h.nt.sent() {
		if n.Key == eventrate.NoteKey(model.EventPermissionApproved) {
			got = append(got, n)
		}
	}
	if len(got) != 1 || got[0].State != eventrate.NoteState || got[0].TaskID != "a1" || got[0].Project != projAlpha ||
		got[0].Priority != notify.PriorityHigh {
		t.Errorf("alarm notes = %+v, want one high-priority note for a1 with state %s", got, eventrate.NoteState)
	}
}
