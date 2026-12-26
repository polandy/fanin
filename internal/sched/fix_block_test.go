package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS WD-34
func TestFixBlockedInDrain(t *testing.T) {
	parallel(t)
	t.Run("WD-34_DP-25_no_fix_lane_question_is_asked_while_a_drain_holds", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.withOwner()
		h.drainSw = drain.New()
		h.drainSw.Start()
		h.laneTask("f1")
		h.start()
		v := model.Liveness{FixBlocked: []model.FixBlock{{Task: "f1", Reason: model.FixBlockNoSlot, Action: "do it"}}}
		asked := func(ctx context.Context) int {
			if err := h.s.raiseFixBlocks(ctx, h.alpha(), v); err != nil {
				t.Errorf("raiseFixBlocks = %v", err)
			}
			qs, err := h.st.OpenQuestions(ctx)
			if err != nil {
				t.Errorf("OpenQuestions = %v", err)
			}
			return len(qs)
		}
		var held, after int
		h.onLoop(func(ctx context.Context) {
			held = asked(ctx)
			if _, err := h.drainSw.Cancel(); err != nil {
				t.Errorf("Cancel = %v", err)
			}
			after = asked(ctx)
		})
		if held != 0 || after != 1 {
			t.Errorf("questions = %d in drain and %d after it, want 0 and 1", held, after)
		}
	})
}

// see SCENARIOS WD-27
func TestFixBlocked(t *testing.T) {
	parallel(t)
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

// see SCENARIOS WD-29
func TestFixBlockedNoSlotWaits(t *testing.T) {
	parallel(t)
	t.Run("WD-29_a_lane_task_without_a_slot_asks_once_and_starts_when_a_slot_frees", func(t *testing.T) {
		cfg := laneConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		// a second project's liveness pass must not forget alpha's blocked lane task.
		cfg.Projects = append(cfg.Projects, gammaProject(config.HostLocal))
		h := newHarness(t, cfg)
		h.withOwner()
		h.addTask(ownerTask("a1"))
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		for _, id := range []model.TaskID{"a1", "f1", "f2"} {
			h.until(h.runIn(RunID(id, 1), model.RunWorking))
		}
		// f3 fixes running lane task f1, so it is admitted past the full lane but finds no physical slot.
		h.laneTask("f3")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: redTest, TaskID: "f1",
				FixTask: "f3"}); err != nil {
				return err
			}
			return tx.AddSuspectWait(ctx, projAlpha, redTest, "f1")
		})
		h.until(func() bool { return len(h.eventsOf("f3", model.EventFixBlocked)) > 0 })
		for range 3 {
			h.quiet()
		}
		if evs := h.eventsOf("f3", model.EventFixBlocked); len(evs) != 1 ||
			evs[0].Attrs[model.AttrReason] != string(model.FixBlockNoSlot) {
			t.Errorf("fix_blocked events = %d, want one no_slot", len(evs))
		}
		if n := len(h.eventsOf("f3", model.EventQuestionAsked)); n != 1 {
			t.Errorf("question_asked events = %d, want 1", n)
		}
		if n := len(h.eventsOf("f3", model.EventQuestionAnswered)); n != 0 {
			t.Errorf("question_answered events = %d, want none while no slot is free", n)
		}
		if qs := h.stallQuestions(); len(qs) != 1 || qs[0].TaskID != "f3" {
			t.Errorf("open stalled questions = %+v, want one of f3", qs)
		}
		h.cancelTask("a1")
		h.until(h.runIn(RunID("f3", 1), model.RunWorking))
		h.quiet()
		if qs := h.stallQuestions(); len(qs) != 0 {
			t.Errorf("open stalled questions = %+v, want none once f3 started", qs)
		}
	})
}
