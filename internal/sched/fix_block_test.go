package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS WD-27
func TestFixBlocked(t *testing.T) {
	t.Run("WD-27_a_stop_hold_over_a_ready_lane_task_raises_one_question_once", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.withOwner()
		h.setHold(model.HoldStop, "")
		h.laneTask("f1")
		h.start()
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		h.quiet()
		qs := h.stallQuestions()
		if len(qs) != 1 || !strings.Contains(qs[0].Question, string(model.FixBlockStopHold)) {
			t.Errorf("questions = %+v, want one naming stop_hold", qs)
		}
		evs := h.eventsOf("f1", model.EventFixBlocked)
		if len(evs) != 1 || evs[0].Attrs[model.AttrReason] != string(model.FixBlockStopHold) {
			t.Errorf("fix_blocked events = %+v, want one stop_hold", evs)
		}
		if q := h.eventsOf("f1", model.EventFixQueued); len(q) != 1 || q[0].Attrs[model.AttrSource] != string(model.FixSourceCI) {
			t.Errorf("fix_queued events = %+v, want one from ci", q)
		}
	})

	t.Run("WD-27_a_lane_task_behind_two_running_lane_tasks_raises_none", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.withOwner()
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.laneTask("f3")
		h.quiet()
		if n := len(h.stallQuestions()); n != 0 {
			t.Errorf("questions = %d, want none: f3 waits for a lane slot", n)
		}
		if n := len(h.eventsOf("f3", model.EventFixBlocked)); n != 0 {
			t.Errorf("fix_blocked events = %d, want none", n)
		}
		if n := len(h.eventsOf("f1", model.EventFixAdmitted)); n != 1 {
			t.Errorf("fix_admitted events of f1 = %d, want 1", n)
		}
	})

	t.Run("WD-27_no_slot_and_store_unreadable_each_raise_one_question_once", func(t *testing.T) {
		for _, reason := range []model.FixBlockReason{model.FixBlockNoSlot, model.FixBlockStoreUnreadable} {
			h := newHarness(t, laneConfig())
			h.withOwner()
			h.laneTask("f1")
			h.start()
			v := model.Liveness{FixBlocked: []model.FixBlock{{Task: "f1", Reason: reason, Action: "do it"}}}
			asked := 0
			h.onLoop(func(ctx context.Context) {
				for range 2 {
					if err := h.s.raiseFixBlocks(ctx, h.alpha(), v); err != nil {
						t.Errorf("raiseFixBlocks = %v", err)
					}
				}
				qs, err := h.st.OpenQuestions(ctx)
				if err != nil {
					t.Errorf("OpenQuestions = %v", err)
				}
				asked = len(qs)
			})
			if asked != 1 {
				t.Errorf("%s: questions = %d, want 1", reason, asked)
			}
			if evs := h.eventsOf("f1", model.EventFixBlocked); len(evs) != 1 || evs[0].Attrs[model.AttrReason] != string(reason) {
				t.Errorf("%s: fix_blocked events = %+v, want one", reason, evs)
			}
		}
	})

	t.Run("WD-27_unreadable_holds_are_an_error_never_a_free_lane", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.start()
		restore := h.renamed("holds")
		h.laneTask("f1")
		var in model.LivenessInput
		var err error
		h.onLoop(func(ctx context.Context) { in, _, err = h.s.livenessInput(ctx, h.alpha()) })
		restore()
		if err == nil || !in.LaneUnreadable {
			t.Errorf("livenessInput = %v, LaneUnreadable = %v; want a read error and the flag", err, in.LaneUnreadable)
		}
		if got := model.Evaluate(in).FixBlocked; len(got) != 1 || got[0].Reason != model.FixBlockStoreUnreadable {
			t.Errorf("FixBlocked = %+v, want store_unreadable", got)
		}
	})
}
