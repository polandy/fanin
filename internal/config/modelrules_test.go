package config

import (
	"errors"
	"strings"
	"testing"
)

const (
	labelCheap    = "cheap"
	labelRisky    = "risky"
	shapeAnalysis = "analysis"
	shapeDecision = "decision"
	pathSchedX    = "internal/sched/x.go"
)

const rulesBlock = `model_rules:
  shapes: {analysis: haiku, decision: opus}
  upgrade: opus
  labels:
    - {label: risky, model: opus}
    - {label: cheap, model: haiku}
  paths:
    - {glob: "internal/sched/**", model: opus}
    - {glob: "docs/", model: haiku}
`

func rulesProject(t *testing.T, extra string) (Config, Project) {
	t.Helper()
	cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + extra}))
	p, _ := cfg.Project("alpha")
	return cfg, p
}

// see SCENARIOS MC-2
//
// TestChooseModel covers SCENARIOS MC-1 and MC-2: a default model per task shape, upgraded by the explicit task
// flag, a label or a listed path, in a fixed precedence; the choice names the rule.
func TestChooseModel(t *testing.T) {
	cfg, p := rulesProject(t, rulesBlock)
	for _, tc := range []struct {
		name      string
		facts     ModelFacts
		wantModel string
		wantRule  string
	}{
		{"MC-1_shape_default", ModelFacts{Shape: shapeAnalysis}, modelHaiku, "shape:analysis"},
		{"MC-1_shape_without_rule_keeps_kind_default", ModelFacts{Shape: "pr"}, modelSonnet, RuleDefault},
		{"MC-1_flag", ModelFacts{Shape: "pr", Upgrade: true}, modelOpus, RuleFlag},
		{"MC-1_label", ModelFacts{Shape: "pr", Labels: []string{"x", labelRisky}}, modelOpus, "label:risky"},
		{"MC-1_path", ModelFacts{Shape: "pr", Paths: []string{"internal/sched/dispatch.go"}}, modelOpus,
			"path:internal/sched/**"},
		{"MC-1_dir_path", ModelFacts{Shape: "pr", Paths: []string{"docs/user/x.md"}}, modelHaiku, "path:docs/"},
		{"MC-1_picked_before_kind_default", ModelFacts{Shape: "pr", Picked: modelHaiku}, modelHaiku, RulePicked},
		{"MC-2_owner_wins_over_flag", ModelFacts{Shape: "pr", Owner: modelHaiku, Upgrade: true}, modelHaiku, RuleOwner},
		{"MC-2_flag_wins_over_label", ModelFacts{Shape: "pr", Upgrade: true, Labels: []string{labelCheap}}, modelOpus,
			RuleFlag},
		{"MC-2_label_wins_over_path", ModelFacts{Shape: "pr", Labels: []string{labelCheap},
			Paths: []string{pathSchedX}}, modelHaiku, "label:cheap"},
		{"MC-2_first_listed_label_wins", ModelFacts{Shape: "pr", Labels: []string{labelCheap, labelRisky}}, modelOpus,
			"label:risky"},
		{"MC-2_path_wins_over_shape", ModelFacts{Shape: shapeAnalysis, Paths: []string{pathSchedX}}, modelOpus,
			"path:internal/sched/**"},
		{"MC-2_shape_wins_over_picked", ModelFacts{Shape: shapeDecision, Picked: modelHaiku}, modelOpus, "shape:decision"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cfg.ChooseModel(p, tc.facts)
			if err != nil || got.Model != tc.wantModel || got.Rule != tc.wantRule {
				t.Errorf("ChooseModel = %+v, %v; want %s by %s", got, err, tc.wantModel, tc.wantRule)
			}
		})
	}
	t.Run("MC-1_no_rules_is_todays_choice", func(t *testing.T) {
		cfg, p := rulesProject(t, "model: opus\n")
		got, err := cfg.ChooseModel(p, ModelFacts{Shape: "pr", Picked: modelHaiku})
		if err != nil || got.Model != modelOpus || got.Rule != RuleProject {
			t.Errorf("ChooseModel = %+v, %v; want opus by %s", got, err, RuleProject)
		}
	})
	t.Run("MC-1_kind_without_models_takes_none", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		beta, _ := cfg.Project("beta")
		got, err := cfg.ChooseModel(beta, ModelFacts{Shape: "pr"})
		if err != nil || got.Model != "" || got.Rule != RuleNone {
			t.Errorf("ChooseModel = %+v, %v; want no model by %s", got, err, RuleNone)
		}
	})
	t.Run("MC-1_task_kind_refuses_a_rule_model_it_does_not_take", func(t *testing.T) {
		p := p
		p.WorkerKind = "headless"
		_, err := cfg.ChooseModel(p, ModelFacts{Shape: shapeDecision})
		if !errors.Is(err, ErrModel) || !strings.Contains(err.Error(), "opus") {
			t.Errorf("ChooseModel = %v, want ErrModel naming opus", err)
		}
	})
}

// TestModelRulesConfig covers SCENARIOS MC-3: a rule model outside the worker kind's models, an unknown shape and a
// bad glob are config errors naming the key; roles.planner is a role of its own.
func TestModelRulesConfig(t *testing.T) {
	for _, tc := range []struct{ name, yaml, ptr string }{
		{"MC-3_unknown_shape_model", "model_rules:\n  shapes: {pr: gpt}\n", "/model_rules/shapes/pr"},
		{"MC-3_unknown_upgrade_model", "model_rules:\n  upgrade: gpt\n", "/model_rules/upgrade"},
		{"MC-3_unknown_label_model", "model_rules:\n  labels:\n    - {label: a, model: gpt}\n", "/model_rules/labels/0/model"},
		{"MC-3_unknown_path_model", "model_rules:\n  paths:\n    - {glob: a/, model: gpt}\n", "/model_rules/paths/0/model"},
		{"MC-3_bad_glob", "model_rules:\n  paths:\n    - {glob: /abs, model: opus}\n", "/model_rules/paths/0/glob"},
		{"MC-3_unknown_planner_model", "roles:\n  planner: {model: gpt}\n", "/roles/planner/model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.yaml})))
			if err == nil || !strings.Contains(err.Error(), tc.ptr) {
				t.Errorf("Load = %v, want an error naming %s", err, tc.ptr)
			}
		})
	}
	t.Run("MC-3_unknown_shape_key", func(t *testing.T) {
		if _, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "model_rules:\n  shapes: {epic: opus}\n"}))); err == nil {
			t.Error("Load accepted an unknown shape")
		}
	})
	t.Run("MC-3_planner_role", func(t *testing.T) {
		cfg, p := rulesProject(t, "roles:\n  planner: {model: opus}\n")
		got, err := cfg.RoleModels(p)
		if err != nil || got.Planner != modelOpus {
			t.Errorf("RoleModels planner = %q, %v; want opus", got.Planner, err)
		}
	})
}

// TestProjectWorkerModel covers SCENARIOS MC-8: worker_model is the model of every task without an explicit model, ahead
// of model_rules and model; the owner and the upgrade flag win; unset keeps MC-1; a bad value is a config error.
func TestProjectWorkerModel(t *testing.T) {
	cfg, p := rulesProject(t, rulesBlock+"worker_model: haiku\nmodel: opus\n")
	for _, tc := range []struct {
		name      string
		facts     ModelFacts
		wantModel string
		wantRule  string
	}{
		{"MC-8_plain_task", ModelFacts{Shape: "pr"}, modelHaiku, RuleWorkerModel},
		{"MC-8_wins_over_label", ModelFacts{Shape: "pr", Labels: []string{labelRisky}}, modelHaiku, RuleWorkerModel},
		{"MC-8_wins_over_picked", ModelFacts{Shape: "pr", Picked: modelSonnet}, modelHaiku, RuleWorkerModel},
		{"MC-8_owner_wins", ModelFacts{Shape: "pr", Owner: modelSonnet}, modelSonnet, RuleOwner},
		{"MC-8_flag_wins", ModelFacts{Shape: "pr", Upgrade: true}, modelOpus, RuleFlag},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cfg.ChooseModel(p, tc.facts)
			if err != nil || got.Model != tc.wantModel || got.Rule != tc.wantRule {
				t.Errorf("ChooseModel = %+v, %v; want %s by %s", got, err, tc.wantModel, tc.wantRule)
			}
		})
	}
	t.Run("MC-8_unset_keeps_todays_choice", func(t *testing.T) {
		cfg, p := rulesProject(t, "")
		got, err := cfg.ChooseModel(p, ModelFacts{Shape: "pr"})
		if err != nil || got.Model != modelSonnet || got.Rule != RuleDefault {
			t.Errorf("ChooseModel = %+v, %v; want sonnet by %s", got, err, RuleDefault)
		}
	})
	t.Run("MC-8_unknown_model_is_a_config_error", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "worker_model: gpt\n"})))
		if err == nil || !strings.Contains(err.Error(), "/worker_model") {
			t.Errorf("Load = %v, want an error naming /worker_model", err)
		}
	})
	t.Run("MC-8_opt_in_model_is_a_config_error", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: optInKinds,
			fileAlpha: alphaYAML + "worker_model: fable\n"})))
		if err == nil || !strings.Contains(err.Error(), "/worker_model") {
			t.Errorf("Load = %v, want an error naming /worker_model", err)
		}
	})
}

// TestWorkerModelSchema covers SCENARIOS MC-8: worker_model is a project key of the schema, not a role key.
func TestWorkerModelSchema(t *testing.T) {
	t.Run("MC-8_role_refuses_worker_model", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "roles:\n  worker: {worker_model: opus}\n"})))
		if err == nil {
			t.Error("Load accepted worker_model inside a role")
		}
	})
	t.Run("MC-8_project_takes_worker_model", func(t *testing.T) {
		if _, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "worker_model: opus\n"}))); err != nil {
			t.Errorf("Load = %v, want worker_model accepted", err)
		}
	})
}
