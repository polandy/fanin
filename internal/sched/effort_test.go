package sched

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

const (
	effortMedium = "medium"
	effortHigh   = "high"
)

// effortConfig is mergeConfig whose claude kind lists an effort ladder.
func effortConfig() config.Config {
	cfg := mergeConfig()
	k := cfg.WorkerKinds[kindCC]
	k.EffortLadder = []string{effortMedium, effortHigh}
	cfg.WorkerKinds[kindCC] = k
	cfg.Projects[0].Budgets.FixRoundsPerRun = 4
	return cfg
}

// effortEvents are the effort steps of task id, as their effort attr.
func (r *mergeRig) effortEvents(id model.TaskID) []string {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventWorkerNudged && ev.Attrs[model.AttrKind] == string(model.NudgeKindEffort) {
			out = append(out, ev.Attrs[model.AttrEffort])
		}
	}
	return out
}

// see SCENARIOS AW-58
func TestEffortStep(t *testing.T) {
	t.Run("AW-58_the_first_red_raises_the_effort_once_before_the_fix_nudge", func(t *testing.T) {
		r := prRig(t, effortConfig(), buildRedPR("h1"))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.rt.sent(run.Worker.Agent)) >= 2 })
		sent := r.rt.sent(run.Worker.Agent)
		if sent[0] != EffortCommand+effortHigh {
			t.Errorf("first prompt = %q, want the effort command", sent[0])
		}
		if sent[1] == EffortCommand+effortHigh {
			t.Errorf("second prompt = %q, want the fix nudge", sent[1])
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		if got := r.run(run.ID).Budget.Effort; got != effortHigh {
			t.Errorf("run effort = %q, want %q", got, effortHigh)
		}
		if diff := cmp.Diff([]string{effortHigh}, r.effortEvents("a1")); diff != "" {
			t.Errorf("effort events (-want +got):\n%s", diff)
		}
	})

	t.Run("AW-58_a_second_red_rolls_over_and_takes_no_second_step", func(t *testing.T) {
		r := prRig(t, effortConfig(), buildRedPR("h1"))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.nudgedWith(run, 2)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.until(r.taskIn("a1", model.TaskRunning))
		r.report(run, donePR)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := r.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("run 1 = %s, want rolled over", got)
		}
		if diff := cmp.Diff([]string{effortHigh}, r.effortEvents("a1")); diff != "" {
			t.Errorf("effort events (-want +got):\n%s", diff)
		}
	})

	t.Run("AW-58_a_kind_without_a_ladder_skips_the_step", func(t *testing.T) {
		cfg := effortConfig()
		k := cfg.WorkerKinds[kindCC]
		k.EffortLadder = nil
		cfg.WorkerKinds[kindCC] = k
		r := prRig(t, cfg, buildRedPR("h1"))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.until(r.taskIn("a1", model.TaskRunning))
		r.report(run, donePR)
		r.nudgedWith(run, 2)
		if got := r.effortEvents("a1"); len(got) != 0 {
			t.Errorf("effort events = %q, want none", got)
		}
		if got := r.run(run.ID).Budget.Effort; got != "" {
			t.Errorf("run effort = %q, want none", got)
		}
		if got := r.run(run.ID).State; got == model.RunRolledOver {
			t.Errorf("run 1 rolled over at the second red; want fix_rounds_per_run to decide")
		}
	})

	t.Run("AW-58_the_ledger_label_of_a_fix_round_carries_the_effort", func(t *testing.T) {
		for _, c := range []struct {
			effort, want string
		}{{"", "fix-2"}, {effortHigh, "fix-2/high"}} {
			phase, label := nudgePhase(prompt.NudgeFix, 1, 2, c.effort)
			if phase != model.PhaseFix || label != c.want {
				t.Errorf("effort %q: phase %q label %q, want fix %q", c.effort, phase, label, c.want)
			}
		}
	})
}
