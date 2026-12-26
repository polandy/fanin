package sched

import (
	"fmt"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// see SCENARIOS GH-75
func TestRedGateNudgeToGoneTerminal(t *testing.T) {
	parallel(t)
	const fixLead = "The gate of your PR is red"
	t.Run("GH-75_a_gone_terminal_starts_a_fresh_run_with_the_fix_prompt_and_asks_nothing", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.withOwner()
		r.rt.promptErrs = map[string]error{AgentName("a1", 1): fmt.Errorf("%w: %w: gone", runtime.ErrPromptRefused, runtime.ErrTerminalGone)}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		starts := r.rt.starts()
		if got := starts[len(starts)-1].Prompt; !strings.Contains(got, fixLead) {
			t.Errorf("fresh run prompt = %q, want the red-gate fix prompt %q in it", got, fixLead)
		}
		if got := r.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("run 1 = %s, want rolled_over", got)
		}
		r.quiet()
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("questions = %d, want none", n)
		}
	})

	t.Run("GH-75_a_live_terminal_that_does_not_answer_is_no_gone_terminal_and_fails_the_task", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.rt.promptErrs = map[string]error{AgentName("a1", 1): fmt.Errorf("%w: terminal busy", runtime.ErrUnreachable)}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskFailed))
		r.quiet()
		if got := r.run(run.ID).State; got != model.RunFailed {
			t.Errorf("run 1 = %s, want failed", got)
		}
		if got := len(r.events("a1", model.EventTaskResumed)); got != 0 {
			t.Errorf("task_resumed = %d, want none", got)
		}
	})

	t.Run("GH-75_a_gone_terminal_with_no_run_left_to_start_asks_the_owner", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		r := prRig(t, cfg, redPR())
		r.withOwner()
		gone := fmt.Errorf("%w: %w: gone", runtime.ErrPromptRefused, runtime.ErrTerminalGone)
		r.rt.promptErrs = map[string]error{AgentName("a1", 1): gone, AgentName("a1", 2): gone}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.questionsOf("a1") == 1 })
	})
}
