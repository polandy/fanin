package doctor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
)

// opencodeProgram lists the models an opencode runtime knows, one provider/model per line.
const opencodeProgram = "opencode"

// models checks the role models of p against the runtime each role runs on, and the reviewer's image input once
// p has a render check.
func (d *doctor) models(ctx context.Context, p config.Project) {
	rm, err := d.cfg.RoleModels(p)
	if err != nil {
		d.add(CheckModels, p.Name, err)
		return
	}
	var problems []string
	if k := d.cfg.Picker.Kind; len(d.cfg.WorkerKinds[k].Models) > 0 && !slices.Contains(d.cfg.WorkerKinds[k].Models, rm.Picker) {
		problems = append(problems, fmt.Sprintf("picker model %q is not a model of kind %s %v; fix roles.picker.model",
			rm.Picker, k, d.cfg.WorkerKinds[k].Models))
	}
	if ms := d.cfg.WorkerKinds[p.WorkerKind].Models; len(ms) > 0 && !slices.Contains(ms, rm.Worker) {
		problems = append(problems, fmt.Sprintf("worker model %q is not a model of kind %s %v; fix roles.worker.model",
			rm.Worker, p.WorkerKind, ms))
	}
	opencode := p.ReviewKind == config.ReviewKindOpencode
	if opencode {
		if err := d.opencodeHas(ctx, rm.Reviewer); err != nil {
			problems = append(problems, err.Error())
		}
	} else if !claudeModel(rm.Reviewer) {
		problems = append(problems, fmt.Sprintf("reviewer model %q is not a Claude model (%s or %s…); fix roles.reviewer.model",
			rm.Reviewer, strings.Join(config.ClaudeAliases, ", "), config.ClaudeModelPrefix))
	}
	if len(problems) > 0 {
		d.add(CheckModels, p.Name, errors.New(strings.Join(problems, "; ")))
	} else {
		d.add(CheckModels, p.Name, nil, fmt.Sprintf("picker=%s worker=%s reviewer=%s", rm.Picker, rm.Worker, rm.Reviewer))
	}
	if !hasRender(p) {
		return
	}
	if opencode {
		d.add(CheckReviewImage, p.Name, fmt.Errorf("reviewer model %q runs on opencode, which does not report image input; "+
			"set review_kind: claude so a render check's screenshots are read", rm.Reviewer))
		return
	}
	d.add(CheckReviewImage, p.Name, nil, "reviewer "+rm.Reviewer+" takes images")
}

// opencodeHas asks opencode for its models and reports a model it does not list; an unanswered call is an error.
func (d *doctor) opencodeHas(ctx context.Context, model string) error {
	out, err := d.run(ctx, nil, opencodeProgram, "models")
	if err != nil {
		return fmt.Errorf("reviewer model %q not checked: %w; install opencode on this host or fix review_kind", model, err)
	}
	if !slices.Contains(strings.Fields(string(out)), model) {
		return fmt.Errorf("reviewer model %q is not listed by `opencode models`; set roles.reviewer.model or review_model "+
			"(review_model defaults to a Claude alias)", model)
	}
	return nil
}

func claudeModel(m string) bool {
	return slices.Contains(config.ClaudeAliases, m) || strings.HasPrefix(m, config.ClaudeModelPrefix)
}

func hasRender(p config.Project) bool {
	return slices.ContainsFunc(p.ReviewChecks, func(c config.ReviewCheck) bool { return c.Kind == config.ReviewCheckRender })
}
