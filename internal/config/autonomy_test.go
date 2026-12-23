package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestAU21AutonomyRejected covers SCENARIOS AU-21: a bad autonomy block is a load error naming key, value and fix.
func TestAU21AutonomyRejected(t *testing.T) {
	const wantMin, gotZero = "want 1", "got 0"
	tests := []struct {
		name  string
		block string
		want  []string
	}{
		{"unknown_policy", "  policy: auto\n", []string{"/autonomy/policy", "'autopilot', 'ask'", `"auto"`}},
		{"zero_answers", "  limits: {answers_per_task: 0}\n", []string{"/autonomy/limits/answers_per_task", wantMin, gotZero}},
		{"zero_resumes", "  limits: {resumes_per_task: 0}\n", []string{"/autonomy/limits/resumes_per_task", wantMin, gotZero}},
		{"zero_new_tasks", "  limits: {new_tasks_per_run: 0}\n", []string{"/autonomy/limits/new_tasks_per_run", wantMin, gotZero}},
		{"zero_merges", "  limits: {merges_per_run: 0}\n", []string{"/autonomy/limits/merges_per_run", wantMin, gotZero}},
		{"unknown_block_key", "  mode: fast\n", []string{"/autonomy", "'mode'", "remove it"}},
		{"unknown_limit", "  limits: {answers: 3}\n", []string{"/autonomy/limits", "'answers'", "remove it"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "autonomy:\n" + tc.block})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

// TestAU21AutonomyDefaults covers SCENARIOS AU-21: a missing key takes the project default, then the built-in value.
func TestAU21AutonomyDefaults(t *testing.T) {
	t.Run("no_keys", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		want := Autonomy{Policy: PolicyAutopilot,
			Limits: AutonomyLimits{AnswersPerTask: 4, ResumesPerTask: 2, NewTasksPerRun: 10, MergesPerRun: 30}}
		alpha, _ := cfg.Project("alpha")
		if diff := cmp.Diff(want, alpha.Autonomy); diff != "" {
			t.Errorf("autonomy (-want +got):\n%s", diff)
		}
	})
	t.Run("defaults_and_project_merge", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{
			fileFanin: faninYAML + "  autonomy:\n    limits: {answers_per_task: 6}\n",
			fileAlpha: alphaYAML + "autonomy: {policy: ask}\n",
		}))
		alpha, _ := cfg.Project("alpha")
		want := Autonomy{Policy: PolicyAsk,
			Limits: AutonomyLimits{AnswersPerTask: 6, ResumesPerTask: 2, NewTasksPerRun: 10, MergesPerRun: 30}}
		if diff := cmp.Diff(want, alpha.Autonomy); diff != "" {
			t.Errorf("autonomy (-want +got):\n%s", diff)
		}
		if alpha.AutoAnswer {
			t.Error("auto_answer = true under policy ask, want false")
		}
	})
}

// TestAU22AutoAnswerAlias covers SCENARIOS AU-22: auto_answer reads as the policy for one release.
func TestAU22AutoAnswerAlias(t *testing.T) {
	const ask, autopilot = "autonomy: {policy: ask}\n", "autonomy: {policy: autopilot}\n"
	const off, on = "auto_answer: false\n", "auto_answer: true\n"
	const fixAlias = "remove auto_answer"
	tests := []struct {
		name     string
		defaults string
		project  string
		policy   AutonomyPolicy
		warns    bool
		errs     []string
	}{
		{name: "false_means_ask", project: off, policy: PolicyAsk, warns: true},
		{name: "true_changes_nothing", project: on, policy: PolicyAutopilot, warns: true},
		{name: "false_in_defaults", defaults: "  " + off, policy: PolicyAsk, warns: true},
		{name: "false_with_ask", project: off + ask, policy: PolicyAsk, warns: true},
		{name: "true_with_autopilot", project: on + autopilot, policy: PolicyAutopilot, warns: true},
		{name: "project_true_over_defaults_false", defaults: "  " + off, project: on, policy: PolicyAutopilot, warns: true},
		{name: "false_with_autopilot", project: off + autopilot,
			errs: []string{"auto_answer false", "autonomy.policy autopilot", fixAlias}},
		{name: "true_with_ask", project: on + ask,
			errs: []string{"auto_answer true", "autonomy.policy ask", fixAlias}},
		{name: "defaults_false_with_project_autopilot", defaults: "  " + off, project: autopilot,
			errs: []string{"auto_answer false", "autonomy.policy autopilot", fixAlias}},
		{name: "nothing_set", policy: PolicyAutopilot},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileFanin: faninYAML + tc.defaults, fileAlpha: alphaYAML + tc.project}))
			cfg, err := Load(dir)
			if tc.errs != nil {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("Load = %v, want ErrInvalid", err)
				}
				for _, w := range tc.errs {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q lacks %q", err, w)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			alpha, _ := cfg.Project("alpha")
			if alpha.Autonomy.Policy != tc.policy || alpha.AutoAnswer != (tc.policy != PolicyAsk) {
				t.Errorf("policy = %q, auto_answer = %v, want %q", alpha.Autonomy.Policy, alpha.AutoAnswer, tc.policy)
			}
			got := strings.Join(cfg.Warnings(), "\n")
			warned := strings.Contains(got, "project alpha: auto_answer") && strings.Contains(got, "autonomy.policy")
			if warned != tc.warns {
				t.Errorf("warnings = %q, want auto_answer warning %v", got, tc.warns)
			}
		})
	}
}
