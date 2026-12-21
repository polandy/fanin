package sched

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// ladderConfig is mergeConfig with the Claude kind climbing haiku, sonnet, opus.
func ladderConfig(ladder ...string) config.Config {
	cfg := mergeConfig()
	k := cfg.WorkerKinds[kindCC]
	k.ModelLadder = ladder
	cfg.WorkerKinds[kindCC] = k
	return cfg
}

// fullLadder is the three-rung ladder most cases climb.
var fullLadder = []string{modelHaiku, modelSonnet, modelOpus}

// spendFixRounds runs the fix rounds of run and reports the red that spends them.
func (r *mergeRig) spendFixRounds(run model.Run) {
	r.t.Helper()
	for i := 1; i <= testBudgets.FixRoundsPerRun; i++ {
		r.redRound(run, i)
	}
	r.report(run, donePR)
}

// nextRun waits until the n-th run of id works and returns it with the model it started on.
func (r *mergeRig) nextRun(id model.TaskID, n int) (model.Run, string) {
	r.t.Helper()
	next := RunID(id, n)
	r.until(r.runIn(next, model.RunWorking))
	return r.run(next), r.startSpec(AgentName(id, n)).Model
}

// escalations are the attrs of id's model_escalated events, oldest first.
func (r *mergeRig) escalations(id model.TaskID) []model.Attrs {
	r.t.Helper()
	var out []model.Attrs
	for _, ev := range r.eventsOf(id, model.EventModelEscalated) {
		out = append(out, ev.Attrs)
	}
	return out
}

// escalated is the attrs of one model_escalated event.
func escalated(from, to, level string, why model.EscalationReason) model.Attrs {
	return model.Attrs{model.AttrFrom: from, model.AttrTo: to, model.AttrReason: string(why),
		model.AttrModelLevel: level}
}

// see SCENARIOS MC-9
func TestModelLadderFixRounds(t *testing.T) {
	t.Run("MC-9_a_task_starts_on_the_first_rung", func(t *testing.T) {
		r := prRig(t, ladderConfig(fullLadder...), redPR())
		r.start()
		r.startPR("a1", "")
		if got := r.startSpec(AgentName("a1", 1)).Model; got != modelHaiku {
			t.Errorf("first run model = %q, want %q", got, modelHaiku)
		}
		if got := r.task("a1"); got.ChosenModel != modelHaiku || got.ModelRule != model.LadderRule(0) || got.ModelLevel != 0 {
			t.Errorf("task model = %q by %q at level %d, want haiku by ladder:0 at 0", got.ChosenModel, got.ModelRule,
				got.ModelLevel)
		}
	})

	t.Run("MC-9_spent_fix_rounds_start_the_next_run_on_the_next_model", func(t *testing.T) {
		r := prRig(t, ladderConfig(fullLadder...), redPR())
		r.start()
		r.spendFixRounds(r.startPR("a1", ""))
		_, got := r.nextRun("a1", 2)
		if got != modelSonnet {
			t.Errorf("second run model = %q, want %q", got, modelSonnet)
		}
		task := r.task("a1")
		if task.ModelLevel != 1 || task.ChosenModel != modelSonnet || task.ModelRule != model.LadderRule(1) {
			t.Errorf("task = level %d, %q by %q; want level 1, sonnet by ladder:1", task.ModelLevel, task.ChosenModel,
				task.ModelRule)
		}
		want := []model.Attrs{escalated(modelHaiku, modelSonnet, "1", model.EscalateFixRounds)}
		if diff := cmp.Diff(want, r.escalations("a1")); diff != "" {
			t.Errorf("model_escalated attrs (-want +got):\n%s", diff)
		}
	})

	t.Run("MC-9_a_restart_keeps_the_level_and_the_next_run_its_model", func(t *testing.T) {
		r := prRig(t, ladderConfig(fullLadder...), redPR())
		r.start()
		r.spendFixRounds(r.startPR("a1", ""))
		r.nextRun("a1", 2)
		r.restart()
		task := r.task("a1")
		if task.ModelLevel != 1 || task.ChosenModel != modelSonnet {
			t.Errorf("task after a restart = level %d on %q, want level 1 on sonnet", task.ModelLevel, task.ChosenModel)
		}
		p, _ := r.s.project(projAlpha)
		got, err := r.s.chooseModel(p, task, modelHaiku)
		if want := (config.ModelChoice{Model: modelSonnet, Rule: model.LadderRule(1)}); err != nil || got != want {
			t.Errorf("next model after a restart = %+v (%v), want %+v", got, err, want)
		}
	})

	t.Run("MC-9_the_budget_check_escalates_a_spent_fix_budget_and_no_other", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			budget model.Budget
			want   string
			level  int
		}{
			{"fix_budget", model.Budget{FixRounds: testBudgets.FixRoundsPerRun + 1}, modelSonnet, 1},
			{"token_budget", model.Budget{BillableTokens: testBudgets.MaxTokensPerRun}, modelHaiku, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				r := prRig(t, ladderConfig(fullLadder...))
				r.start()
				run := r.startPR("a1", "")
				r.spend(run.ID, tc.budget)
				if _, got := r.nextRun("a1", 2); got != tc.want {
					t.Errorf("second run model = %q, want %q", got, tc.want)
				}
				if got := r.task("a1").ModelLevel; got != tc.level {
					t.Errorf("level = %d, want %d", got, tc.level)
				}
			})
		}
	})
}

// see SCENARIOS MC-10
func TestModelLadderReview(t *testing.T) {
	t.Run("MC-10_a_second_not_ready_review_hands_over_on_the_next_model", func(t *testing.T) {
		r := prRig(t, ladderConfig(fullLadder...), reviewRedPR())
		r.start()
		run := r.startPR("a1", "")
		r.reviewRound(run, 1)
		r.f.answer(headed(reviewRedPR(), "head2"))
		r.report(run, donePR)
		_, got := r.nextRun("a1", 2)
		if got != modelSonnet {
			t.Errorf("second run model = %q, want %q", got, modelSonnet)
		}
		if n := len(r.rt.sent(run.Worker.Agent)); n != 1 {
			t.Errorf("review nudges sent = %d, want the first one only", n)
		}
		want := []model.Attrs{escalated(modelHaiku, modelSonnet, "1", model.EscalateReviewNotReady)}
		if diff := cmp.Diff(want, r.escalations("a1")); diff != "" {
			t.Errorf("model_escalated attrs (-want +got):\n%s", diff)
		}
		r.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.RolloverReviewNotReady))
	})
}

// see SCENARIOS MC-11
func TestModelLadderLimits(t *testing.T) {
	t.Run("MC-11_the_top_rung_takes_the_path_without_a_ladder", func(t *testing.T) {
		r := prRig(t, ladderConfig(modelHaiku, modelSonnet), redPR())
		r.start()
		run := r.startPR("a1", "")
		models := []string{r.startSpec(AgentName("a1", 1)).Model}
		for n := 2; n <= testBudgets.MaxRunsPerTask; n++ {
			r.f.answer(causePR(fmt.Sprintf("ci%d", n), n))
			r.spendFixRounds(run)
			var m string
			run, m = r.nextRun("a1", n)
			models = append(models, m)
		}
		r.f.answer(causePR("ci-last", 9))
		r.spendFixRounds(run)
		r.until(r.taskIn("a1", model.TaskPaused))
		if diff := cmp.Diff([]string{modelHaiku, modelSonnet, modelSonnet}, models); diff != "" {
			t.Errorf("run models (-want +got):\n%s", diff)
		}
		if got := r.escalations("a1"); len(got) != 1 {
			t.Errorf("model_escalated = %v, want the one to sonnet", got)
		}
		want := PausedDetail + "a1-3: fix budget spent: fix round 3 of 2; 3 of 3 runs used"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
	})

	t.Run("MC-11_an_owner_model_pins_the_model", func(t *testing.T) {
		r := prRig(t, ladderConfig(fullLadder...), redPR())
		r.start()
		task := ownerTask("a1")
		task.OwnerModel = modelOpus
		r.addTask(task)
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		r.spendFixRounds(r.run(RunID("a1", 1)))
		if _, got := r.nextRun("a1", 2); got != modelOpus {
			t.Errorf("second run model = %q, want the owner's %q", got, modelOpus)
		}
		if got := r.task("a1"); got.ModelLevel != 0 || got.ModelRule != config.RuleOwner {
			t.Errorf("task = level %d by %q, want level 0 by owner", got.ModelLevel, got.ModelRule)
		}
		if got := r.escalations("a1"); len(got) != 0 {
			t.Errorf("model_escalated = %v, want none", got)
		}
	})

	t.Run("MC-11_an_unreadable_gate_answer_escalates_nothing", func(t *testing.T) {
		r := prRig(t, ladderConfig(fullLadder...), redPR())
		r.start()
		run := r.startPR("a1", "")
		for i := 1; i <= testBudgets.FixRoundsPerRun; i++ {
			r.redRound(run, i)
		}
		before := r.f.prCalls()
		r.f.fail(forge.ErrNetwork)
		r.report(run, donePR)
		r.until(func() bool { return r.f.prCalls() > before })
		r.quiet()
		if got := r.escalations("a1"); len(got) != 0 {
			t.Errorf("model_escalated = %v, want none", got)
		}
		if got := r.task("a1"); got.ModelLevel != 0 || len(r.runs("a1")) != 1 {
			t.Errorf("task level %d with %d runs, want level 0 and the one run", got.ModelLevel, len(r.runs("a1")))
		}
	})
}
