package sched

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

func TestStallSparesBusyRun(t *testing.T) {
	parallel(t)
	spared := func(t *testing.T, h *harness, id model.TaskID, want string) {
		t.Helper()
		run := h.startOwner(id)
		for range 3 {
			h.advance(stallAfter)
		}
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Fatalf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no nudge while the run is busy", got)
		}
		if !strings.Contains(h.logs.String(), "stall spared: "+want) {
			t.Errorf("logs lack the %q spared line:\n%s", want, h.logs)
		}
	}

	t.Run("AW-33_a_held_verification_lease_is_not_stalled", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		if _, err := h.st.TakeLease(t.Context(), store.LeaseRequest{Project: projAlpha, TaskID: "a1",
			Kind: model.LeaseGate, Term: 10 * stallAfter}); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			h.advance(stallAfter)
		}
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Fatalf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no nudge under a held lease", got)
		}
		if !strings.Contains(h.logs.String(), "stall spared: "+spareLease) {
			t.Errorf("logs lack the lease spared line:\n%s", h.logs)
		}
	})

	t.Run("AW-33_a_tool_call_in_flight_is_not_stalled", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.busy = &fakeBusy{signal: BusyToolCall}
		h.start()
		spared(t, h, "a1", string(BusyToolCall))
	})

	t.Run("AW-33_a_child_process_using_cpu_is_not_stalled", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.busy = &fakeBusy{signal: BusyChildCPU}
		h.start()
		spared(t, h, "a1", string(BusyChildCPU))
	})

	t.Run("AW-33_a_silent_run_is_still_nudged", func(t *testing.T) {
		h := newHarness(t, testConfig())
		fb := &fakeBusy{}
		h.busy = fb
		h.start()
		run := h.startOwner("a1")
		h.advance(stallAfter)
		if got := h.nudged(run.Worker.Agent, 1); !cmp.Equal(got, []string{nudgeText(t, prompt.NudgeStall)}) {
			t.Errorf("prompts = %q, want the stall nudge", got)
		}
		if fb.reads == 0 {
			t.Error("the busy probe was never read before the nudge")
		}
	})

	t.Run("AW-33_a_busy_run_is_nudged_once_it_goes_silent", func(t *testing.T) {
		h := newHarness(t, testConfig())
		fb := &fakeBusy{signal: BusyChildCPU}
		h.busy = fb
		h.start()
		run := h.startOwner("a1")
		h.advance(2 * stallAfter)
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Fatalf("prompts = %q, want none while busy", got)
		}
		fb.set("")
		h.advance(stallAfter)
		if got := h.nudged(run.Worker.Agent, 1); !cmp.Equal(got, []string{nudgeText(t, prompt.NudgeStall)}) {
			t.Errorf("prompts = %q, want the stall nudge", got)
		}
	})
}
