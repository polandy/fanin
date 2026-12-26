package sched

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
)

// unsentIdle is an idle event whose input box still holds fanin's pasted text.
func unsentIdle() runtime.RunEvent {
	return runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: "all set",
		Tail: "all set\n\n❯ [Pasted text #1 +21 lines]\n"}
}

func TestUnsentInputSubmitted(t *testing.T) {
	parallel(t)
	t.Run("AW-44_restart_with_unsent_input_presses_enter_and_keeps_the_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContinueNudges: ContinueNudges, SecureNudges: SecureNudges})
		h.restart()
		h.send(run.Worker.Agent, unsentIdle())
		h.until(func() bool { return len(h.rt.pressed(run.Worker.Agent)) == 1 })
		h.quiet()
		if got := h.rt.pressed(run.Worker.Agent); !cmp.Equal(got, []string{runtime.KeyEnter}) {
			t.Errorf("presses = %q, want one Enter", got)
		}
		if got := h.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("question_asked = %q, want none", got)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want none: the unsent text gets Enter only", got)
		}
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working", got)
		}
	})

	t.Run("AW-44_unsent_input_still_there_after_the_enter_takes_todays_ladder", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.nudged(run.Worker.Agent, 1)
		h.send(run.Worker.Agent, unsentIdle())
		h.noBackground() // the Enter is pressed off the loop
		h.send(run.Worker.Agent, unsentIdle())
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := h.rt.pressed(run.Worker.Agent); len(got) != 1 {
			t.Errorf("presses = %q, want one Enter", got)
		}
		if got := h.lastTaskDetail("a1"); !strings.Contains(got, MessageNotSubmitted) {
			t.Errorf("task detail = %q, want %q", got, MessageNotSubmitted)
		}
	})

	t.Run("AW-44_a_failed_enter_falls_through_to_todays_ladder", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContinueNudges: ContinueNudges, SecureNudges: SecureNudges})
		h.rt.mu.Lock()
		h.rt.pressErr = fmt.Errorf("%w: terminal busy", runtime.ErrPromptRefused)
		h.rt.mu.Unlock()
		h.send(run.Worker.Agent, unsentIdle())
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := h.lastTaskDetail("a1"); !strings.Contains(got, MessageNotSubmitted) {
			t.Errorf("task detail = %q, want %q", got, MessageNotSubmitted)
		}
	})

	t.Run("AW-44_a_stall_with_unsent_input_presses_enter_instead_of_the_stall_ladder", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		ev := unsentIdle()
		ev.Type, ev.Reason = runtime.RunEventStalled, runtime.StallUnsentInput
		h.send(run.Worker.Agent, ev)
		h.until(func() bool { return len(h.rt.pressed(run.Worker.Agent)) == 1 })
		h.quiet()
		if got := h.rt.pressed(run.Worker.Agent); !cmp.Equal(got, []string{runtime.KeyEnter}) {
			t.Errorf("presses = %q, want one Enter", got)
		}
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working", got)
		}
	})

	t.Run("AW-45_a_nudge_left_unsent_gets_enter_and_the_run_goes_on", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.rt.mu.Lock()
		h.rt.promptErrs = map[string]error{run.Worker.Agent: fmt.Errorf("%w: stayed in the box", runtime.ErrNotSubmitted)}
		h.rt.mu.Unlock()
		h.send(run.Worker.Agent, idle())
		h.until(func() bool {
			return len(h.rt.pressed(run.Worker.Agent)) == 1 || h.run(run.ID).State == model.RunFailed
		})
		h.quiet()
		if got := h.rt.sent(run.Worker.Agent); !cmp.Equal(got, []string{nudgeText(t, prompt.NudgeContinue)}) {
			t.Errorf("prompts = %q, want the continue nudge once", got)
		}
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working, not failed", got)
		}
	})

	t.Run("AW-45_a_nudge_left_unsent_whose_enter_fails_fails_the_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.rt.mu.Lock()
		h.rt.promptErrs = map[string]error{run.Worker.Agent: fmt.Errorf("%w: stayed in the box", runtime.ErrNotSubmitted)}
		h.rt.pressErr = errors.New("terminal busy")
		h.rt.mu.Unlock()
		h.send(run.Worker.Agent, idle())
		h.until(h.runIn(run.ID, model.RunFailed))
	})
}

// titledUnsentIdle is an idle event whose tail is a real fanin worker's screen: a titled input box (--name) with a
// no-break space after ❯ and fanin's collapsed nudge in it.
func titledUnsentIdle() runtime.RunEvent {
	return runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: "DONE PR #428 review=pending",
		Tail: "DONE PR #428 review=pending\n\n──────── fanin · feat(analysis): a file result · fanin-344-1 ─\n" +
			"❯\u00a0[Pasted text #2 +15 lines]\n────────────────\n  fanin fanin-344-run-1 · context 11%\n" +
			"  ⏵⏵ auto mode on (shift+tab to cycle) · PR #428\n"}
}

// lastStateAttrs is the attrs of task id's last task_state event.
func (h *harness) lastStateAttrs(id model.TaskID) model.Attrs {
	h.t.Helper()
	all := h.attrs(id, model.EventTaskState)
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

func TestUnsentTitledBox(t *testing.T) {
	parallel(t)
	t.Run("AW-48_restart_with_a_nudge_in_a_titled_box_presses_enter_instead_of_blocking", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContinueNudges: ContinueNudges, SecureNudges: SecureNudges})
		h.restart()
		h.send(run.Worker.Agent, titledUnsentIdle())
		h.until(func() bool {
			return len(h.rt.pressed(run.Worker.Agent)) == 1 || h.task("a1").State != model.TaskRunning
		})
		h.quiet()
		if got := h.rt.pressed(run.Worker.Agent); !cmp.Equal(got, []string{runtime.KeyEnter}) {
			t.Errorf("presses = %q, want one Enter", got)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s (%s), want running", got, h.lastTaskDetail("a1"))
		}
	})

	t.Run("AW-48_a_nudge_the_enter_cannot_submit_blocks_named_with_resume_recommended", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContinueNudges: ContinueNudges, SecureNudges: SecureNudges})
		h.rt.mu.Lock()
		h.rt.pressErr = fmt.Errorf("%w: terminal busy", runtime.ErrPromptRefused)
		h.rt.mu.Unlock()
		h.send(run.Worker.Agent, titledUnsentIdle())
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := h.lastTaskDetail("a1"); !strings.Contains(got, MessageNotSubmitted) {
			t.Errorf("task detail = %q, want %q", got, MessageNotSubmitted)
		}
		if got := h.lastStateAttrs("a1")[model.AttrResume]; got != model.AttrTrue {
			t.Errorf("task_state %s = %q, want %q: the owner question recommends resume", model.AttrResume, got, model.AttrTrue)
		}
	})

	t.Run("AW-48_a_silent_stop_with_unpushed_work_blocks_with_resume_recommended", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.up.commits = []string{"4d5e6f keep this too"}
		h.start()
		run := h.startOwner("a1")
		h.spend(run.ID, model.Budget{ContinueNudges: ContinueNudges, SecureNudges: SecureNudges})
		h.send(run.Worker.Agent, idle())
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		if got := h.lastTaskDetail("a1"); !strings.Contains(got, NoStatus) {
			t.Errorf("task detail = %q, want %q", got, NoStatus)
		}
		if got := h.lastStateAttrs("a1")[model.AttrResume]; got != model.AttrTrue {
			t.Errorf("task_state %s = %q, want %q: the owner question recommends resume", model.AttrResume, got, model.AttrTrue)
		}
	})
}
