package sched

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/plan"
)

const labelRisky = "risky"

func ruledConfig() config.Config {
	cfg := testConfig()
	cfg.Projects[0].ModelRules = config.ModelRules{
		Upgrade: modelOpus,
		Labels:  []config.LabelRule{{Label: labelRisky, Model: modelOpus}},
		Paths:   []config.PathRule{{Glob: "internal/sched/**", Model: modelOpus}},
	}
	return cfg
}

// see SCENARIOS MC-4
//
// TestModelRules covers SCENARIOS MC-4 and MC-5: the model of a run follows the project's rules, the choice and
// its rule are stored on the task, and a stored choice is kept by later runs.
func TestModelRules(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name     string
		task     model.Task
		picked   string
		want     string
		wantRule string
	}{
		{"MC-4_label", model.Task{Labels: []string{labelRisky}}, modelHaiku, modelOpus, "label:" + labelRisky},
		{"MC-4_flag", model.Task{Upgrade: true}, modelHaiku, modelOpus, config.RuleFlag},
		{"MC-4_path", model.Task{AllowedPaths: []string{"internal/sched/x.go"}}, modelHaiku, modelOpus,
			"path:internal/sched/**"},
		{"MC-4_picked_without_a_rule", model.Task{}, modelHaiku, modelHaiku, config.RulePicked},
		{"MC-4_owner_wins", model.Task{OwnerModel: modelHaiku, Upgrade: true}, "", modelHaiku, config.RuleOwner},
		{"MC-5_stored_choice_is_kept", model.Task{Upgrade: true, ChosenModel: modelHaiku, ModelRule: "label:cheap"}, "",
			modelHaiku, "label:cheap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, ruledConfig())
			h.pk.res = pick.Result{Task: flakyTask, Model: tc.picked}
			h.start()
			task := tc.task
			task.ID, task.Title = "a1", titleLoop
			h.addTask(task)
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			if got := h.rt.starts()[0].Model; got != tc.want {
				t.Errorf("run model = %q, want %q", got, tc.want)
			}
			got := h.task("a1")
			if got.ChosenModel != tc.want || got.ModelRule != tc.wantRule || got.Model() != tc.want {
				t.Errorf("task model = %q by %q (Model() %q), want %q by %q", got.ChosenModel, got.ModelRule, got.Model(),
					tc.want, tc.wantRule)
			}
		})
	}
	t.Run("MC-5_a_restart_keeps_the_choice", func(t *testing.T) {
		h := newHarness(t, ruledConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop, OwnerTask: true, Labels: []string{labelRisky}})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.restart()
		if got := h.task("a1"); got.ChosenModel != modelOpus || got.ModelRule != "label:"+labelRisky {
			t.Errorf("task model = %q by %q after a restart, want opus by label:risky", got.ChosenModel, got.ModelRule)
		}
	})
}

// see SCENARIOS MC-6
//
// TestPlannerRole covers SCENARIOS MC-6: a plan run takes roles.planner.model; without it the task's worker model.
func TestPlannerRole(t *testing.T) {
	parallel(t)
	for _, tc := range []struct{ name, role, want string }{
		{"MC-6_planner_role", modelOpus, modelOpus},
		{"MC-6_without_role_the_worker_model", "", modelSonnet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.Projects[0].Roles.Planner.Model = tc.role
			pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
			h := newHarness(t, cfg)
			h.withOwner()
			h.planner = pl
			h.start()
			h.addTask(planTask("p1"))
			h.until(h.taskIn("p1", model.TaskNeedsOwner))
			var models []string
			for _, r := range pl.requests() {
				models = append(models, r.Model)
			}
			if diff := cmp.Diff([]string{tc.want}, models); diff != "" {
				t.Errorf("plan models (-want +got):\n%s", diff)
			}
		})
	}
}

// TestOptInModelRun covers SCENARIOS MC-7: an explicit owner model that the kind marks opt-in reaches the run, and the
// run command line carries it.
func TestOptInModelRun(t *testing.T) {
	parallel(t)
	const modelFable = "fable"
	optIn := func() config.Config {
		cfg := testConfig()
		k := cfg.WorkerKinds[kindCC]
		k.Models = append(k.Models, modelFable)
		k.OptInModels = []string{modelFable}
		cfg.WorkerKinds[kindCC] = k
		return cfg
	}
	t.Run("MC-7_owner_model_reaches_the_run", func(t *testing.T) {
		h := newHarness(t, optIn())
		h.pk.res = pick.Result{Task: flakyTask, Model: modelHaiku}
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop, OwnerModel: modelFable})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.rt.starts()[0].Model; got != modelFable {
			t.Errorf("run model = %q, want %q", got, modelFable)
		}
		if got := h.task("a1"); got.ModelRule != config.RuleOwner {
			t.Errorf("model rule = %q, want %q", got.ModelRule, config.RuleOwner)
		}
	})
}

// TestWorkerModelFixTask covers SCENARIOS MC-8: a ci-hold fix task fanind created (no explicit model) runs on the
// project's worker_model; without it, on today's model.
func TestWorkerModelFixTask(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name        string
		workerModel string
		task        model.Task
		want        string
		wantRule    string
	}{
		{"MC-8_fix_task_gets_worker_model", modelOpus, model.Task{}, modelOpus, config.RuleWorkerModel},
		{"MC-8_without_setting_todays_model", "", model.Task{}, modelSonnet, config.RuleDefault},
		{"MC-8_explicit_model_kept", modelOpus, model.Task{OwnerModel: modelHaiku}, modelHaiku, config.RuleOwner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.Projects[0].WorkerModel = tc.workerModel
			h := newHarness(t, cfg)
			h.pk.res = pick.Result{Task: flakyTask, Model: modelHaiku}
			h.start()
			task := tc.task
			task.ID, task.Title, task.OwnerTask = "a1", titleLoop, true
			h.addTask(task)
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			if got := h.rt.starts()[0].Model; got != tc.want {
				t.Errorf("run model = %q, want %q", got, tc.want)
			}
			if got := h.task("a1"); got.ModelRule != tc.wantRule {
				t.Errorf("model rule = %q, want %q", got.ModelRule, tc.wantRule)
			}
		})
	}
}
