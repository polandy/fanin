package config

import "slices"

// ClaudeModelPrefix starts a full Claude model id; the aliases are ClaudeAliases.
const ClaudeModelPrefix = "claude-"

// ClaudeAliases are the Claude model aliases every Claude runtime takes.
var ClaudeAliases = []string{"haiku", "sonnet", "opus"}

// RoleModels are the models the three roles of a project run with once the defaults are applied.
type RoleModels struct {
	Picker   string
	Worker   string
	Reviewer string
	// Planner is the model of a plan run; empty means the plan task's worker model.
	Planner string
}

// applyRoles lets the roles block win over the plain model and review_model keys, so the rest of the daemon
// reads one value.
func (p *Project) applyRoles() {
	if m := p.Roles.Worker.Model; m != "" {
		p.Model = m
	}
	if m := p.Roles.Reviewer.Model; m != "" {
		p.ReviewModel = m
	}
}

// RoleModels returns the model of each role of p: the roles block, else today's choice (the global picker model,
// the project or kind-default worker model, review_model). The worker model is empty for a kind without models.
func (c Config) RoleModels(p Project) (RoleModels, error) {
	w, err := c.WorkerModel(p, "", "")
	if err != nil {
		return RoleModels{}, err
	}
	picker := c.Picker.Model
	if m := p.Roles.Picker.Model; m != "" {
		picker = m
	}
	return RoleModels{Picker: picker, Worker: w, Reviewer: p.ReviewModel, Planner: p.Roles.Planner.Model}, nil
}

// checkRoles checks the roles block of one project against the models of its kinds.
func (c Config) checkRoles(path string, p Project, kind WorkerKind) error {
	for _, r := range []struct {
		ptr, model string
		kind       WorkerKind
	}{
		{"/roles/worker/model", p.Roles.Worker.Model, kind},
		{"/roles/picker/model", p.Roles.Picker.Model, c.WorkerKinds[c.Picker.Kind]},
		{"/roles/planner/model", p.Roles.Planner.Model, kind},
	} {
		if r.model != "" && slices.Contains(r.kind.OptInModels, r.model) {
			return refErr(path, r.ptr, r.model, ruleModelOptIn, "an opt-in model; only --model selects it",
				"drop it from the role")
		}
	}
	if m := p.Roles.Worker.Model; m != "" && len(kind.Models) > 0 && !slices.Contains(kind.Models, m) {
		return refErr(path, "/roles/worker/model", m, ruleModelKnown, "not a model of kind "+p.WorkerKind,
			"use one of its models in "+fileWorkerKinds)
	}
	if m := p.Roles.Picker.Model; m != "" && len(c.WorkerKinds[c.Picker.Kind].Models) > 0 &&
		!slices.Contains(c.WorkerKinds[c.Picker.Kind].Models, m) {
		return refErr(path, "/roles/picker/model", m, ruleModelKnown, "not a model of the picker kind "+c.Picker.Kind,
			"use one of its models in "+fileWorkerKinds)
	}
	if m := p.Roles.Planner.Model; m != "" && len(kind.Models) > 0 && !slices.Contains(kind.Models, m) {
		return refErr(path, "/roles/planner/model", m, ruleModelKnown, "not a model of kind "+p.WorkerKind,
			"use one of its models in "+fileWorkerKinds)
	}
	return nil
}

// Roles are the per-project model overrides by role.
type Roles struct {
	Picker   Role `yaml:"picker,omitempty"`
	Worker   Role `yaml:"worker,omitempty"`
	Reviewer Role `yaml:"reviewer,omitempty"`
	Planner  Role `yaml:"planner,omitempty"`
}

// Role is the model one role runs with.
type Role struct {
	Model string `yaml:"model,omitempty"`
}
