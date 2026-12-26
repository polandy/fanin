package sched

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
)

// unackedWords are the last words of a stalled worker that took no message.
const unackedWords = "waits for nothing"

// stalledBy is a stalled event of reason with a tail.
func stalledBy(reason runtime.StallReason) runtime.RunEvent {
	return runtime.RunEvent{Type: runtime.RunEventStalled, Reason: reason, LastWords: unackedWords, Tail: unackedWords}
}

func TestUnacknowledgedMessage(t *testing.T) {
	parallel(t)
	t.Run("AW-62_an_unacknowledged_message_takes_the_stall_ladder", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, stalledBy(runtime.StallUnacked))
		got := h.nudged(run.Worker.Agent, 1)
		if !cmp.Equal(got, []string{nudgeText(t, prompt.NudgeStall)}) {
			t.Errorf("prompts = %q, want the stall nudge", got)
		}
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.StallUnacknowledged))
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.send(run.Worker.Agent, stalledBy(runtime.StallUnacked))
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.RolloverStall))
		h.handedOverFor(MessageUnacked)
	})
}

func TestPasteBroken(t *testing.T) {
	parallel(t)
	t.Run("AW-63_a_paste_broken_stall_hands_over_without_a_nudge_or_enter", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, stalledBy(runtime.StallPasteBroken))
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.RolloverStall))
		h.handedOverFor(PasteBroken)
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no stall nudge pasted onto half a paste", got)
		}
		if got := h.rt.pressed(run.Worker.Agent); len(got) != 0 {
			t.Errorf("presses = %q, want no Enter", got)
		}
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.StallPasteBroken))
	})

	t.Run("AW-63_a_nudge_whose_paste_broke_gets_no_enter_and_hands_over", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.rt.mu.Lock()
		h.rt.promptErrs = map[string]error{run.Worker.Agent: fmt.Errorf("%w: half the text in the box", runtime.ErrPasteBroken)}
		h.rt.mu.Unlock()
		h.send(run.Worker.Agent, idle())
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.RolloverStall))
		h.handedOverFor(PasteBroken)
		if got := h.rt.pressed(run.Worker.Agent); len(got) != 0 {
			t.Errorf("presses = %q, want no Enter on a broken paste", got)
		}
		if got := h.run(run.ID).State; got == model.RunFailed {
			t.Errorf("run = %s, want it handed over, not failed", got)
		}
	})
}

// handedOverFor checks that a run_state event of task a1 names cause.
func (h *harness) handedOverFor(cause string) {
	h.t.Helper()
	for _, d := range h.events("a1", model.EventRunState) {
		if strings.Contains(d, cause) {
			return
		}
	}
	h.t.Errorf("run_state details = %q, want one naming %q", h.events("a1", model.EventRunState), cause)
}
