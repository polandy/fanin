package sched

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// queueKinds lists the kinds of the queue_waiting events of id in order.
func (h *harness) queueKinds(id model.TaskID) []string {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventQueueWaiting {
			out = append(out, ev.Attrs[model.AttrKind])
		}
	}
	return out
}

// see SCENARIOS SF-31
func TestQueueWaiting(t *testing.T) {
	t.Run("SF-31_a_queued_task_records_its_wait_kind_once_per_change", func(t *testing.T) {
		h := gatingConfig(2)(t)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		h.quiet()
		want := []string{string(model.WaitSlotsBusy)}
		if d := cmp.Diff(want, h.queueKinds("a2")); d != "" {
			t.Fatalf("queue_waiting kinds (-want +got):\n%s", d)
		}
		h.setHold(model.HoldStop, "")
		h.quiet()
		want = append(want, string(model.WaitHold))
		if d := cmp.Diff(want, h.queueKinds("a2")); d != "" {
			t.Errorf("queue_waiting kinds after the hold (-want +got):\n%s", d)
		}
	})
	t.Run("SF-31_a_task_that_starts_at_once_records_no_wait", func(t *testing.T) {
		h := gatingConfig(2)(t)
		h.start()
		h.startOwner("a1")
		h.quiet()
		if got := h.queueKinds("a1"); len(got) != 0 {
			t.Errorf("queue_waiting kinds of a1 = %v, want none", got)
		}
	})
}
