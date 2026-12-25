package sched

import (
	"context"
	"slices"
	"testing"
	"time"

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
	parallel(t)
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
	// waitingBehindAHold has a2 queued with slots_busy and then hold recorded, the hold lifted again.
	waitingBehindAHold := func(t *testing.T) *harness {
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
		return h
	}
	twice := []string{string(model.WaitSlotsBusy), string(model.WaitHold)}
	thrice := append(slices.Clone(twice), string(model.WaitSlotsBusy))
	t.Run("SF-31_a_kind_that_returns_within_the_window_is_recorded_once_it_passed", func(t *testing.T) {
		h := waitingBehindAHold(t)
		h.advance(queueWaitWindow - time.Second)
		if d := cmp.Diff(twice, h.queueKinds("a2")); d != "" {
			t.Fatalf("queue_waiting kinds within the window (-want +got):\n%s", d)
		}
		h.advance(time.Second)
		if d := cmp.Diff(thrice, h.queueKinds("a2")); d != "" {
			t.Errorf("queue_waiting kinds after the window (-want +got):\n%s", d)
		}
	})
	t.Run("SF-31_a_new_third_kind_is_recorded_at_once", func(t *testing.T) {
		h := waitingBehindAHold(t)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q-a2", TaskID: "a2", Project: projAlpha, Question: "which?",
				Options: []model.Option{{Label: "a"}, {Label: "b"}}})
			return err
		})
		h.quiet()
		want := append(slices.Clone(twice), string(model.WaitOwnerQuestion))
		if d := cmp.Diff(want, h.queueKinds("a2")); d != "" {
			t.Errorf("queue_waiting kinds (-want +got):\n%s", d)
		}
	})
	t.Run("SF-31_a_reopened_store_writes_no_duplicate_within_the_window", func(t *testing.T) {
		h := waitingBehindAHold(t)
		h.restart()
		h.quiet()
		h.quiet()
		if d := cmp.Diff(twice, h.queueKinds("a2")); d != "" {
			t.Fatalf("queue_waiting kinds after the restart (-want +got):\n%s", d)
		}
		h.advance(queueWaitWindow)
		if d := cmp.Diff(thrice, h.queueKinds("a2")); d != "" {
			t.Errorf("queue_waiting kinds after the window (-want +got):\n%s", d)
		}
	})
	t.Run("SF-31_an_alternating_kind_records_at_most_two_events_a_minute", func(t *testing.T) {
		const passes, perMinute, minutes = 600, 2, 10
		h := gatingConfig(2)(t)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		for i := 1; i < passes; i++ {
			h.clk.Advance(time.Second)
			if i%2 == 1 {
				h.setHold(model.HoldStop, "")
			} else {
				h.liftHolds()
			}
			h.quiet()
		}
		got := len(h.queueKinds("a2"))
		// Two short of the cap: a pass may fall on either side of a window's end.
		if most := perMinute * minutes; got > most || got < most-perMinute {
			t.Errorf("queue_waiting events = %d, want %d to %d", got, most-perMinute, most)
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
