package config

import (
	"errors"
	"strings"
	"testing"
)

const modelFable = "fable"

const optInKinds = `kinds:
  claude:
    runtime: herdr
    models: [haiku, sonnet, opus, fable]
    opt_in_models: [fable]
    default_model: sonnet
  opencode:
    runtime: herdr
  headless:
    runtime: headless
    models: [haiku, sonnet]
    default_model: haiku
picker:
  kind: headless
  model: haiku
`

func optInProject(t *testing.T, extra string) (Config, Project) {
	t.Helper()
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: optInKinds, fileAlpha: alphaYAML + extra}))
	p, _ := cfg.Project("alpha")
	return cfg, p
}

// TestOptInModelNeverChosenByRules covers SCENARIOS MC-7: no task shape, label, path, flag or picked model yields
// an opt-in model; the owner's explicit model does.
func TestOptInModelNeverChosenByRules(t *testing.T) {
	cfg, p := optInProject(t, rulesBlock)
	for _, shape := range []string{"pr", shapeAnalysis, shapeDecision, "plan"} {
		for _, f := range []ModelFacts{
			{Shape: shape},
			{Shape: shape, Upgrade: true},
			{Shape: shape, Labels: []string{labelRisky, labelCheap}},
			{Shape: shape, Paths: []string{pathSchedX}},
			{Shape: shape, Picked: modelOpus},
		} {
			got, err := cfg.ChooseModel(p, f)
			if err != nil || got.Model == modelFable {
				t.Errorf("MC-7_%s: ChooseModel(%+v) = %+v, %v; want a model other than fable", shape, f, got, err)
			}
		}
		if got, err := cfg.WorkerModel(p, "", ""); err != nil || got == modelFable {
			t.Errorf("MC-7_%s: WorkerModel = %q, %v", shape, got, err)
		}
	}
	t.Run("MC-7_picker_naming_fable_is_refused", func(t *testing.T) {
		if _, err := cfg.ChooseModel(p, ModelFacts{Shape: "pr", Picked: modelFable}); !errors.Is(err, ErrModel) ||
			!strings.Contains(err.Error(), "--model") {
			t.Errorf("ChooseModel = %v, want ErrModel naming --model", err)
		}
		if _, err := cfg.WorkerModel(p, "", modelFable); !errors.Is(err, ErrModel) {
			t.Errorf("WorkerModel = %v, want ErrModel", err)
		}
	})
	t.Run("MC-7_explicit_model_is_accepted", func(t *testing.T) {
		got, err := cfg.ChooseModel(p, ModelFacts{Shape: "pr", Owner: modelFable, Upgrade: true})
		if err != nil || got.Model != modelFable || got.Rule != RuleOwner {
			t.Errorf("ChooseModel = %+v, %v; want fable by %s", got, err, RuleOwner)
		}
		if got, err := cfg.WorkerModel(p, modelFable, ""); err != nil || got != modelFable {
			t.Errorf("WorkerModel = %q, %v; want fable", got, err)
		}
	})
	t.Run("MC-7_unknown_model_is_refused", func(t *testing.T) {
		if _, err := cfg.ChooseModel(p, ModelFacts{Shape: "pr", Owner: "gpt"}); !errors.Is(err, ErrModel) {
			t.Errorf("ChooseModel = %v, want ErrModel", err)
		}
	})
}

// TestOptInModelConfig covers SCENARIOS MC-7: a config that makes an opt-in model a default, a rule, the project
// model or the picker's is refused naming the key.
func TestOptInModelConfig(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edits map[string]string
		file  string
		ptr   string
	}{
		{"MC-7_default_model", map[string]string{fileWorkerKinds: strings.Replace(optInKinds, "default_model: sonnet",
			"default_model: fable", 1)}, fileWorkerKinds, "/kinds/claude/default_model"},
		{"MC-7_not_in_models", map[string]string{fileWorkerKinds: strings.Replace(optInKinds, "opt_in_models: [fable]",
			"opt_in_models: [gpt]", 1)}, fileWorkerKinds, "/kinds/claude/opt_in_models/0"},
		{"MC-7_project_model", map[string]string{fileAlpha: alphaYAML + "model: fable\n"}, fileAlpha, "/model"},
		{"MC-7_role_worker", map[string]string{fileAlpha: alphaYAML + "roles:\n  worker: {model: fable}\n"}, fileAlpha,
			"/roles/worker/model"},
		{"MC-7_role_planner", map[string]string{fileAlpha: alphaYAML + "roles:\n  planner: {model: fable}\n"}, fileAlpha,
			"/roles/planner/model"},
		{"MC-7_shape_rule", map[string]string{fileAlpha: alphaYAML + "model_rules:\n  shapes: {pr: fable}\n"}, fileAlpha,
			"/model_rules/shapes/pr"},
		{"MC-7_upgrade_rule", map[string]string{fileAlpha: alphaYAML + "model_rules:\n  upgrade: fable\n"}, fileAlpha,
			"/model_rules/upgrade"},
		{"MC-7_label_rule", map[string]string{fileAlpha: alphaYAML + "model_rules:\n  labels:\n    - {label: a, model: fable}\n"},
			fileAlpha, "/model_rules/labels/0/model"},
		{"MC-7_path_rule", map[string]string{fileAlpha: alphaYAML + "model_rules:\n  paths:\n    - {glob: a/, model: fable}\n"},
			fileAlpha, "/model_rules/paths/0/model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := with(map[string]string{fileWorkerKinds: optInKinds})
			for k, v := range tc.edits {
				files[k] = v
			}
			_, err := Load(writeTree(t, files))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.ptr) {
				t.Errorf("Load = %v, want ErrInvalid naming %s", err, tc.ptr)
			}
		})
	}
	t.Run("MC-7_picker_model", func(t *testing.T) {
		kinds := strings.Replace(optInKinds, "headless:\n    runtime: headless\n    models: [haiku, sonnet]",
			"headless:\n    runtime: headless\n    models: [haiku, sonnet, fable]\n    opt_in_models: [fable]", 1)
		kinds = strings.Replace(kinds, "  model: haiku", "  model: fable", 1)
		_, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: kinds})))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "/picker/model") {
			t.Errorf("Load = %v, want ErrInvalid naming /picker/model", err)
		}
	})
}
