package sched

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// twoProjectGating is gatingConfig(2) plus a second fanin project gamma with one slot.
func twoProjectGating(t *testing.T) *harness {
	cfg := testConfig()
	cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, 2
	gamma := cfg.Projects[0]
	gamma.Name, gamma.Path = projGamma, pathGamma
	cfg.Projects = append(cfg.Projects, gamma)
	return newHarness(t, cfg)
}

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
	t.Run("SF-31_a_pass_over_one_project_keeps_the_wait_kinds_of_the_others", func(t *testing.T) {
		h := twoProjectGating(t)
		h.start()
		h.startOwner("a1")
		g1 := ownerTask("g1")
		g1.Project = projGamma
		h.addTask(g1)
		h.until(h.runIn(RunID("g1", 1), model.RunWorking))
		h.addTask(ownerTask("a2"))
		g2 := ownerTask("g2")
		g2.Project = projGamma
		h.addTask(g2)
		for range 5 {
			h.quiet()
		}
		want := []string{string(model.WaitSlotsBusy)}
		for _, id := range []model.TaskID{"a2", "g2"} {
			if d := cmp.Diff(want, h.queueKinds(id)); d != "" {
				t.Errorf("queue_waiting kinds of %s (-want +got):\n%s", id, d)
			}
		}
	})
	t.Run("SF-31_a_restart_records_no_wait_again", func(t *testing.T) {
		h := gatingConfig(2)(t)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		h.restart()
		h.quiet()
		h.quiet()
		want := []string{string(model.WaitSlotsBusy)}
		if d := cmp.Diff(want, h.queueKinds("a2")); d != "" {
			t.Errorf("queue_waiting kinds after the restart (-want +got):\n%s", d)
		}
	})
	t.Run("SF-31_a_kind_that_changes_and_returns_records_three", func(t *testing.T) {
		h := gatingConfig(2)(t)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		h.setHold(model.HoldStop, "")
		h.quiet()
		h.liftHolds()
		h.quiet()
		h.quiet()
		want := []string{string(model.WaitSlotsBusy), string(model.WaitHold), string(model.WaitSlotsBusy)}
		if d := cmp.Diff(want, h.queueKinds("a2")); d != "" {
			t.Errorf("queue_waiting kinds (-want +got):\n%s", d)
		}
	})
	t.Run("SF-31_a_task_that_leaves_the_queue_loses_its_stored_kind", func(t *testing.T) {
		h := gatingConfig(2)(t)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a2", model.TaskCanceled, "dropped")
		})
		h.quiet()
		h.quiet()
		kinds, err := h.st.QueueWaits(t.Context(), projAlpha)
		if err != nil {
			t.Fatal(err)
		}
		if len(kinds) != 0 {
			t.Errorf("stored wait kinds = %v, want none", kinds)
		}
	})
}
