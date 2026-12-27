package config

import (
	"fmt"
	"maps"
	"slices"

	"github.com/polandy/fanin/internal/pathglob"
)

// ModelRules choose the worker model of a task without a model call (SCENARIOS MC-1).
type ModelRules struct {
	// Shapes is the default model per task shape.
	Shapes map[string]string `yaml:"shapes,omitempty"`
	// Upgrade is the model of a task started with the upgrade flag.
	Upgrade string      `yaml:"upgrade,omitempty"`
	Labels  []LabelRule `yaml:"labels,omitempty"`
	Paths   []PathRule  `yaml:"paths,omitempty"`
}

// LabelRule names the model of a task that carries Label.
type LabelRule struct {
	Label string `yaml:"label"`
	Model string `yaml:"model"`
}

// PathRule names the model of a task whose allowed_paths match Glob.
type PathRule struct {
	Glob  string `yaml:"glob"`
	Model string `yaml:"model"`
}

// The rules that can choose a model, as recorded with it; a label, path or shape rule adds its key.
const (
	RuleOwner   = "owner"
	RuleFlag    = "flag"
	RuleProject = "project"
	// RuleWorkerModel is the rule of a project's worker_model.
	RuleWorkerModel = "worker_model"
	RulePicked      = "picked"
	RuleDefault     = "default"
	// RuleNone is the rule of a worker kind that takes no model.
	RuleNone         = "none"
	ruleLabelPrefix  = "label:"
	rulePathPrefix   = "path:"
	ruleShapePrefix  = "shape:"
	modelRulesPtr    = "/model_rules"
	modelRulesShapes = modelRulesPtr + "/shapes"
)

// ModelFacts are the inputs of ChooseModel: what a task says about itself.
type ModelFacts struct {
	// Shape is the task shape name.
	Shape string
	// Owner is the model the owner named; Picked the one the picker named.
	Owner, Picked string
	// Upgrade is the task's explicit upgrade flag.
	Upgrade bool
	Labels  []string
	// Paths are the task's allowed_paths.
	Paths []string
}

// ModelChoice is a chosen model and the rule that chose it.
type ModelChoice struct {
	Model string
	Rule  string
}

// ChooseModel picks the worker model of a task of p by fixed rules: the owner's model, the upgrade flag, a label,
// a path, the shape default, then the project model, the picked model and the kind default. A model the task's
// worker kind does not take is ErrModel; a kind without models takes none.
func (c Config) ChooseModel(p Project, f ModelFacts) (ModelChoice, error) {
	kind, ok := c.WorkerKinds[p.WorkerKind]
	if !ok {
		return ModelChoice{}, fmt.Errorf("%w: project %s: worker kind %q is not in %s", ErrModel, p.Name, p.WorkerKind,
			fileWorkerKinds)
	}
	if len(kind.Models) == 0 {
		return ModelChoice{Rule: RuleNone}, nil
	}
	if c.LeftWeakKind(p) {
		// the project's model settings name the aliases of its own kind; the submitter's upgrade flag stands
		p.ModelRules, p.WorkerModel, p.Model = ModelRules{Upgrade: p.ModelRules.Upgrade}, "", ""
		if !slices.Contains(kind.Models, f.Picked) {
			f.Picked = ""
		}
	}
	got := p.ModelRules.choose(f)
	if p.WorkerModel != "" && got.Rule != RuleOwner && got.Rule != RuleFlag {
		got = ModelChoice{p.WorkerModel, RuleWorkerModel}
	}
	if got.Model == "" {
		for _, r := range []ModelChoice{{p.Model, RuleProject}, {f.Picked, RulePicked}, {kind.DefaultModel, RuleDefault}} {
			if r.Model != "" {
				got = r
				break
			}
		}
	}
	if got.Model == "" {
		return ModelChoice{}, fmt.Errorf("%w: project %s: no model for kind %s; set default_model in %s", ErrModel,
			p.Name, p.WorkerKind, fileWorkerKinds)
	}
	if got.Rule != RuleOwner && slices.Contains(kind.OptInModels, got.Model) {
		return ModelChoice{}, errOptIn(p, got.Model, p.WorkerKind)
	}
	if !slices.Contains(kind.Models, got.Model) {
		return ModelChoice{}, fmt.Errorf("%w: project %s: model %q (rule %s) is not one of kind %s's models %v; "+
			"pick one of them", ErrModel, p.Name, got.Model, got.Rule, p.WorkerKind, kind.Models)
	}
	return got, nil
}

// LeftWeakKind reports whether p, as a run sees it, is on another kind than its configured weak one.
func (c Config) LeftWeakKind(p Project) bool {
	set, ok := c.Project(p.Name)
	return ok && set.WorkerKind != p.WorkerKind && c.WorkerKinds[set.WorkerKind].IsWeak()
}

// choose applies the owner, flag, label, path and shape rules; the zero choice means none matched.
func (r ModelRules) choose(f ModelFacts) ModelChoice {
	if f.Owner != "" {
		return ModelChoice{f.Owner, RuleOwner}
	}
	if f.Upgrade && r.Upgrade != "" {
		return ModelChoice{r.Upgrade, RuleFlag}
	}
	for _, l := range r.Labels {
		if slices.Contains(f.Labels, l.Label) {
			return ModelChoice{l.Model, ruleLabelPrefix + l.Label}
		}
	}
	for _, pr := range r.Paths {
		if slices.ContainsFunc(f.Paths, func(path string) bool { return pathglob.Match(pr.Glob, path) }) {
			return ModelChoice{pr.Model, rulePathPrefix + pr.Glob}
		}
	}
	if m := r.Shapes[f.Shape]; m != "" {
		return ModelChoice{m, ruleShapePrefix + f.Shape}
	}
	return ModelChoice{}
}

// checkModelRules checks every model and glob of p's model_rules against the models of its worker kind.
func checkModelRules(path string, p Project, kind WorkerKind) error {
	known := func(ptr, m string) error {
		if slices.Contains(kind.OptInModels, m) {
			return refErr(path, ptr, m, ruleModelOptIn, "an opt-in model of kind "+p.WorkerKind,
				"drop it from model_rules; only --model selects it")
		}
		if m == "" || len(kind.Models) == 0 || slices.Contains(kind.Models, m) {
			return nil
		}
		return refErr(path, ptr, m, ruleModelKnown, "not a model of kind "+p.WorkerKind,
			"use one of its models in "+fileWorkerKinds)
	}
	r := p.ModelRules
	for _, shape := range slices.Sorted(maps.Keys(r.Shapes)) {
		if err := known(pointer(modelRulesShapes, shape), r.Shapes[shape]); err != nil {
			return err
		}
	}
	if err := known(modelRulesPtr+"/upgrade", r.Upgrade); err != nil {
		return err
	}
	for i, l := range r.Labels {
		if err := known(pointer(modelRulesPtr+"/labels", fmt.Sprint(i), "model"), l.Model); err != nil {
			return err
		}
	}
	for i, pr := range r.Paths {
		if err := pathglob.Validate([]string{pr.Glob}); err != nil {
			return refErr(path, pointer(modelRulesPtr+"/paths", fmt.Sprint(i), "glob"), pr.Glob, ruleGlob,
				"no valid glob ("+err.Error()+")", "give a repo-relative path or glob such as internal/sched/**")
		}
		if err := known(pointer(modelRulesPtr+"/paths", fmt.Sprint(i), "model"), pr.Model); err != nil {
			return err
		}
	}
	return nil
}
