package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// gatingConfig is a single-slot project with room for activePRs open PRs.
func gatingConfig(activePRs int) func(*testing.T) *harness {
	return func(t *testing.T) *harness {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, activePRs
		return newHarness(t, cfg)
	}
}

// seedGating stores task id in gating whose reported run keeps slot 1.
func (h *harness) seedGating(id model.TaskID) {
	h.t.Helper()
	h.seedOpenPR(id, model.TaskGating)
	h.sql(`UPDATE runs SET state = 'reported' WHERE task_id = '` + string(id) + `'`)
}

// awaitSlotWait arms gate polls of id until one answered red with no slot free, which re-arms the poll after SlotRepoll;
// a read already in flight may still answer the earlier pending state first.
func (r *mergeRig) awaitSlotWait(id model.TaskID) {
	r.t.Helper()
	r.until(func() bool {
		all, err := r.st.ArmedTimers(r.t.Context())
		if err != nil {
			r.t.Fatal(err)
		}
		for _, tm := range all {
			if tm.TaskID == id && tm.Kind == gate.TimerPoll && tm.DueAt.Equal(r.clk.Now().Add(SlotRepoll)) {
				return true
			}
		}
		r.armGateTimer(id)
		return false
	})
}

// see SCENARIOS CH-9
func TestGatingFreesSlot(t *testing.T) {
	parallel(t)
	t.Run("CH-9_a_gating_task_frees_the_slot_for_the_next_queued_task", func(t *testing.T) {
		h := gatingConfig(2)(t)
		h.seedGating("a1")
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if got := h.runs("a2")[0].Slot; got != 2 {
			t.Errorf("a2 slot = %d, want 2, past the number the gating run keeps", got)
		}
	})

	t.Run("CH-9_a_running_task_still_holds_its_slot", func(t *testing.T) {
		h := gatingConfig(2)(t)
		h.start()
		h.startOwner("a1")
		h.addTask(ownerTask("a2"))
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while a1 works", len(runs))
		}
	})

	t.Run("CH-9_the_PR_lane_still_blocks_at_max_active_prs", func(t *testing.T) {
		h := gatingConfig(1)(t)
		h.seedGating("a1")
		h.addTask(ownerTask("a2"))
		h.start()
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none: the gating PR fills max_active_prs", len(runs))
		}
	})
}

// see SCENARIOS CH-11
func TestGatingCountsSurviveRestart(t *testing.T) {
	parallel(t)
	t.Run("CH-11_restart_keeps_the_slot_count", func(t *testing.T) {
		h := gatingConfig(3)(t)
		h.seedGating("a1")
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.addTask(ownerTask("a3"))
		h.restart()
		h.quiet()
		if runs := h.runs("a3"); len(runs) != 0 {
			t.Errorf("a3 runs = %d, want none: a2 holds the only slot", len(runs))
		}
		if got := h.run(RunID("a2", 1)).State; got != model.RunWorking {
			t.Errorf("a2 run = %s, want %s", got, model.RunWorking)
		}
	})

	t.Run("CH-11_restart_keeps_the_PR_lane_count", func(t *testing.T) {
		h := gatingConfig(1)(t)
		h.seedGating("a1")
		h.addTask(ownerTask("a2"))
		h.start()
		h.restart()
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none: the gating PR fills max_active_prs", len(runs))
		}
	})
}

// see SCENARIOS CH-10
func TestGateReturnNeedsSlot(t *testing.T) {
	parallel(t)
	t.Run("CH-10_a_red_return_waits_for_a_slot_and_goes_before_queued_new_work", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, 4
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
		r.addTask(ownerTask("a3"))
		r.f.answer(redPR())
		r.awaitSlotWait("a1")
		if got := r.task("a1").State; got != model.TaskGating {
			t.Fatalf("a1 = %s (%s), want %s while a2 holds the slot", got, r.lastDetail("a1"), model.TaskGating)
		}
		if n := len(r.rt.sent(first.Worker.Agent)); n != 0 {
			t.Errorf("a1 nudges = %d, want none without a slot", n)
		}
		r.report(r.run(RunID("a2", 1)), model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "x"})
		r.until(r.taskIn("a1", model.TaskRunning))
		r.nudgedWith(first, 1)
		r.quiet()
		if runs := r.runs("a3"); len(runs) != 0 {
			t.Errorf("a3 runs = %d, want none: the returned a1 holds the slot", len(runs))
		}
	})
	t.Run("CH-10_a_fix_lane_return_may_use_the_extra_slot", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, 4
		cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute),
			NociAfterPolls: 5, MaxPolls: 10}
		r := prRig(t, cfg, pendingPR())
		r.gates = &fakeGates{forge: r.f, kind: forge.KindGitea}
		r.start()
		first := r.startPR("a1", "")
		r.report(first, donePR)
		r.until(r.taskIn("a1", model.TaskGating))
		r.until(func() bool { return r.run(first.ID).State == model.RunReported })
		r.sql(`UPDATE tasks SET fix_lane = 1 WHERE id = 'a1'`)
		r.addTask(ownerTask("a2"))
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		r.f.answer(redPR())
		r.armGateTimer("a1")
		r.until(r.taskIn("a1", model.TaskRunning))
		r.nudgedWith(first, 1)
	})
	t.Run("CH-10_a_waiting_return_whose_gate_turns_green_stops_reserving_the_slot", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, 4
		cfg.Projects[0].Merge.Policy = config.MergePolicyGo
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
		r.f.answer(redPR())
		r.awaitSlotWait("a1")
		r.f.answer(greenPR())
		r.until(func() bool {
			if r.hasEvent("a1", model.EventGateVerdict)() {
				return true
			}
			r.armGateTimer("a1")
			return false
		})
		r.addTask(ownerTask("a3"))
		r.report(r.run(RunID("a2", 1)), model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "x"})
		r.until(r.runIn(RunID("a3", 1), model.RunWorking))
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want %s waiting for the go", got, model.TaskGating)
		}
	})

	t.Run("CH-10_a_waiting_return_that_left_gating_stops_reserving_the_slot", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, 4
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
		r.f.answer(redPR())
		r.awaitSlotWait("a1")
		r.sql(`UPDATE tasks SET state = 'canceled' WHERE id = 'a1'`)
		r.addTask(ownerTask("a3"))
		r.report(r.run(RunID("a2", 1)), model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "x"})
		r.until(r.runIn(RunID("a3", 1), model.RunWorking))
	})
}

// see SCENARIOS CH-10
func TestSlotWaitFailClosed(t *testing.T) {
	parallel(t)
	t.Run("CH-10_an_unreadable_store_is_an_error_never_a_free_slot", func(t *testing.T) {
		h := gatingConfig(2)(t)
		h.seedGating("a1")
		h.start()
		h.stop()
		p := h.cfg.Projects[0]
		h.s.slotWaits["a1"] = &slotWait{}
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		if _, err := h.s.returnMax(ctx, p, "a1"); err == nil {
			t.Error("returnMax = nil, want the store error")
		}
		if _, err := h.s.awaitSlot(ctx, p, model.Run{TaskID: "a1"}); err == nil {
			t.Error("awaitSlot = nil, want the store error")
		}
		if err := h.s.reserveReturns(ctx, p, &load{}); err == nil {
			t.Error("reserveReturns = nil, want the store error")
		}
		if err := h.s.regateRed(ctx, mergeJob{p: p, run: model.Run{TaskID: "a1"}}, gate.Result{}); err == nil {
			t.Error("regateRed = nil, want the store error")
		}
		if _, err := h.s.nudgesOf(ctx, "a1", prompt.NudgeRegate); err == nil {
			t.Error("nudgesOf = nil, want the store error")
		}
		if err := h.s.fill(ctx, p); err == nil {
			t.Error("fill = nil, want the store error")
		}
		h.s.closeAllStale(ctx)
		st, err := store.Open(ctx, h.path, h.clk, store.WithoutSync())
		if err != nil {
			t.Fatal(err)
		}
		h.st = st
	})
}

// see SCENARIOS SF-29
func TestSlotWaitStartedOnce(t *testing.T) {
	parallel(t)
	t.Run("SF-29_a_waiting_return_appends_slot_wait_started_once_across_re-polls", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, 4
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
		r.f.answer(redPR())
		r.awaitSlotWait("a1")
		for range 2 {
			r.clk.Advance(SlotRepoll)
			r.awaitSlotWait("a1")
		}
		if got := r.events("a1", model.EventSlotWaitStarted); len(got) != 1 {
			t.Errorf("slot_wait_started events = %d (%v), want 1 across three polls", len(got), got)
		}
		if got := r.events("a1", model.EventSlotWaitStarted); len(got) != 1 || !strings.Contains(got[0], "ready task skipped: no slot") {
			t.Errorf("slot_wait_started details = %v, want the reason %q", got, "ready task skipped: no slot")
		}
		if n := strings.Count(r.logs.String(), "sched: ready task skipped"); n != 1 {
			t.Errorf("ready task skipped log lines = %d, want 1 per wait:\n%s", n, r.logs)
		}
		for _, want := range []string{"task_id=a1", "reason_class=self", "no slot"} {
			if !strings.Contains(r.logs.String(), want) {
				t.Errorf("logs lack %q:\n%s", want, r.logs)
			}
		}
	})
}
