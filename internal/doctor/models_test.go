package doctor_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
)

const (
	kindsWithModels = "kinds:\n  claude:\n    runtime: herdr\n    models: [haiku, sonnet, opus]\n    default_model: sonnet\n" +
		"  headless:\n    runtime: headless\n    models: [haiku, sonnet]\n    default_model: haiku\n" +
		"picker:\n  kind: headless\n  model: haiku\n"
	alphaBase     = "path: /r/alpha\nhost: local\nforge: github\nbase: main\nmax_parallel: 1\n"
	renderCheck   = "review_checks:\n  - kind: render\n    artifact: shots\n"
	opencodeModel = "ollama/qwen3-coder"
	cmdOpencode   = "opencode models"
)

func modelsCfg(t *testing.T, alpha string) string {
	t.Helper()
	return writeConfig(t, func(f map[string]string) {
		f["worker-kinds.yaml"] = kindsWithModels
		f["projects/alpha.yaml"] = alpha
	})
}

func opencodeRunner() *fakeRunner {
	r := healthy()
	r.answers[cmdOpencode] = "ollama/other\n" + opencodeModel + "\n"
	return r
}

// TestDoctorModels covers SCENARIOS RL-2 and RL-3: every role's model must exist for its runtime, and a project
// with a render check needs a reviewer that takes images.
func TestDoctorModels(t *testing.T) {
	t.Run("RL-2_default_models_are_ok", func(t *testing.T) {
		got := find(t, run(t, modelsCfg(t, alphaBase), healthy(), env), doctor.CheckModels, projAlpha)
		if got.Status != doctor.OK || !strings.Contains(got.Detail, "picker=haiku worker=sonnet reviewer=sonnet") {
			t.Errorf("models = %s %q, want ok naming the three models", got.Status, got.Detail)
		}
	})

	t.Run("RL-2_roles_models_are_checked", func(t *testing.T) {
		got := find(t, run(t, modelsCfg(t, alphaBase+"roles:\n  picker: {model: sonnet}\n  worker: {model: opus}\n  reviewer: {model: claude-opus-5-5}\n"),
			healthy(), env), doctor.CheckModels, projAlpha)
		if got.Status != doctor.OK || !strings.Contains(got.Detail, "picker=sonnet worker=opus reviewer=claude-opus-5-5") {
			t.Errorf("models = %s %q", got.Status, got.Detail)
		}
	})

	t.Run("RL-2_unknown_claude_reviewer_model_fails", func(t *testing.T) {
		got := find(t, run(t, modelsCfg(t, alphaBase+"roles:\n  reviewer: {model: gpt-5}\n"), healthy(), env),
			doctor.CheckModels, projAlpha)
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "gpt-5") {
			t.Errorf("models = %s %q, want fail naming gpt-5", got.Status, got.Detail)
		}
	})

	t.Run("RL-2_opencode_reviewer_model_must_be_listed", func(t *testing.T) {
		cfg := alphaBase + "review_kind: opencode\n"
		ok := find(t, run(t, modelsCfg(t, cfg+"review_model: "+opencodeModel+"\n"), opencodeRunner(), env),
			doctor.CheckModels, projAlpha)
		if ok.Status != doctor.OK {
			t.Errorf("listed model = %s %q, want ok", ok.Status, ok.Detail)
		}
		bad := find(t, run(t, modelsCfg(t, cfg+"review_model: ollama/missing\n"), opencodeRunner(), env),
			doctor.CheckModels, projAlpha)
		if bad.Status != doctor.Fail || !strings.Contains(bad.Detail, "ollama/missing") {
			t.Errorf("unlisted model = %s %q, want fail naming it", bad.Status, bad.Detail)
		}
	})

	t.Run("RL-2_opencode_that_does_not_answer_is_an_error_not_a_verdict", func(t *testing.T) {
		r := healthy()
		got := find(t, run(t, modelsCfg(t, alphaBase+"review_kind: opencode\nreview_model: "+opencodeModel+"\n"), r, env),
			doctor.CheckModels, projAlpha)
		if got.Status != doctor.Fail || got.Detail == "" {
			t.Errorf("models = %s %q, want fail with a cause", got.Status, got.Detail)
		}
	})

	t.Run("RL-3_render_with_a_claude_reviewer_is_ok", func(t *testing.T) {
		got := find(t, run(t, modelsCfg(t, alphaBase+renderCheck), healthy(), env), doctor.CheckReviewImage, projAlpha)
		if got.Status != doctor.OK {
			t.Errorf("review-image = %s %q, want ok", got.Status, got.Detail)
		}
	})

	t.Run("RL-3_render_with_an_opencode_reviewer_fails", func(t *testing.T) {
		cfg := alphaBase + renderCheck + "review_kind: opencode\nreview_model: " + opencodeModel + "\n"
		got := find(t, run(t, modelsCfg(t, cfg), opencodeRunner(), env), doctor.CheckReviewImage, projAlpha)
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "review_kind: claude") {
			t.Errorf("review-image = %s %q, want fail naming the fix", got.Status, got.Detail)
		}
	})

	t.Run("RL-3_no_render_check_no_image_row", func(t *testing.T) {
		for _, r := range run(t, modelsCfg(t, alphaBase), healthy(), env) {
			if r.Check == doctor.CheckReviewImage && r.Subject == projAlpha {
				t.Errorf("unexpected review-image row %+v", r)
			}
		}
	})
}
