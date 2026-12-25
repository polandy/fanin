package sched

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// returnSlotsRig is a one-slot project with returns extra slots for gate returns, a1 gating and a2 holding the slot.
func returnSlotsRig(t *testing.T, returns int) (*mergeRig, model.Run) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs, cfg.Projects[0].ReturnSlots = 1, 4, returns
	cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute),
		NociAfterPolls: 5, MaxPolls: 10}
	r := prRig(t, cfg, pendingPR())
	r.gates = &fakeGates{forge: r.f, kind: forge.KindGitea}
	r.start()
	first := r.startPR("a1", "")
	r.report(first, donePR)
	r.until(r.taskIn("a1", model.TaskGating))
	r.until(func() bool { return r.run(first.ID).State == model.RunReported })
	r.addTask(ownerTask("a2"))
	r.until(r.runIn(RunID("a2", 1), model.RunWorking))
	return r, first
}

// see SCENARIOS CH-54
func TestReturnSlots(t *testing.T) {
	parallel(t)
	t.Run("CH-54_a_gate_return_uses_a_return_slot_and_new_work_does_not", func(t *testing.T) {
		r, first := returnSlotsRig(t, 1)
		r.addTask(ownerTask("a3"))
		r.f.answer(redPR())
		r.armGateTimer("a1")
		r.until(r.taskIn("a1", model.TaskRunning))
		r.nudgedWith(first, 1)
		if r.hasEvent("a1", model.EventSlotWaitStarted)() {
			t.Errorf("a1 waited for a slot, want it returned through the return slot at once")
		}
		r.quiet()
		if runs := r.runs("a3"); len(runs) != 0 {
			t.Errorf("a3 runs = %d, want none: a return slot never starts new work", len(runs))
		}
	})
	t.Run("CH-54_return_max_adds_the_return_slots_to_every_gate_return", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			returns int
			lane    bool
			want    int
		}{
			{"no return slots", 0, false, 2},
			{"return slots", 2, false, 4},
			{"fix lane without return slots", 0, true, 2 + model.DefaultFixLaneSlots},
			{"fix lane with return slots", 2, true, 4 + model.DefaultFixLaneSlots},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := gatingConfig(4)(t)
				h.cfg.Projects[0].MaxParallel, h.cfg.Projects[0].ReturnSlots = 2, tc.returns
				h.seedGating("a1")
				if tc.lane {
					h.sql(`UPDATE tasks SET fix_lane = 1 WHERE id = 'a1'`)
				}
				h.start()
				h.stop()
				got, err := h.s.returnMax(t.Context(), h.cfg.Projects[0], "a1")
				if err != nil || got != tc.want {
					t.Errorf("returnMax = %d, %v, want %d", got, err, tc.want)
				}
			})
		}
	})
}
