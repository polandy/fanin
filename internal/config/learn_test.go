package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestLearn: see SCENARIOS LR-1, LR-6, LR-7; the learn block, its defaults and the guarded paths it refuses.
func TestLearn(t *testing.T) {
	t.Run("LR-1_off_by_default_with_threshold_five", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		got := mustProject(t, cfg, "alpha").Learn
		if diff := cmp.Diff(Learn{Threshold: 10, Evidence: 5, MinTasks: 5, MinDrop: 50, CurateAfter: 5, MaxOpen: 1,
			MaxPerWeek: 3, MaxTokensPerWeek: 20_000_000}, got); diff != "" {
			t.Errorf("Learn (-want +got):\n%s", diff)
		}
		if got.On() {
			t.Error("On = true without allowed_paths, want learning off by default")
		}
	})
	t.Run("LR-1_on_with_allowed_paths", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
			"learn:\n  threshold: 3\n  evidence: 2\n  allowed_paths: [AGENTS.md, CLAUDE.md, .claude/skills/verify-web/, scripts/lint/**]\n"}))
		got := mustProject(t, cfg, "alpha").Learn
		want := Learn{Threshold: 3, Evidence: 2, MinTasks: 5, MinDrop: 50, CurateAfter: 5, MaxOpen: 1,
			MaxPerWeek: 3, MaxTokensPerWeek: 20_000_000,
			AllowedPaths: []string{"AGENTS.md", "CLAUDE.md", ".claude/skills/verify-web/", "scripts/lint/**"}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Learn (-want +got):\n%s", diff)
		}
		if !got.On() {
			t.Error("On = false with allowed_paths, want learning on")
		}
	})
	t.Run("LR-11_min_tasks_and_min_drop_are_set_and_bounded", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "learn:\n  min_tasks: 8\n  min_drop: 30\n"}))
		if got := mustProject(t, cfg, "alpha").Learn; got.MinTasks != 8 || got.MinDrop != 30 {
			t.Errorf("Learn = %+v, want min_tasks 8 and min_drop 30", got)
		}
		for _, bad := range []string{"learn:\n  min_tasks: 0\n", "learn:\n  min_drop: 0\n", "learn:\n  min_drop: 101\n"} {
			if _, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + bad}))); err == nil {
				t.Errorf("Load of %q = nil error, want the range refused", bad)
			}
		}
	})
	t.Run("LR-15_curate_after_and_instruction_budget_are_set_and_bounded", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
			"learn:\n  curate_after: 3\n  instruction_budget: 20000\n"}))
		if got := mustProject(t, cfg, "alpha").Learn; got.CurateAfter != 3 || got.InstructionBudget != 20000 {
			t.Errorf("Learn = %+v, want curate_after 3 and instruction_budget 20000", got)
		}
		for _, bad := range []string{"learn:\n  curate_after: 0\n", "learn:\n  curate_after: 101\n",
			"learn:\n  instruction_budget: 0\n"} {
			if _, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + bad}))); err == nil {
				t.Errorf("Load of %q = nil error, want the range refused", bad)
			}
		}
	})
	t.Run("LR-1_enabled_false_turns_it_off", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
			"learn:\n  enabled: false\n  allowed_paths: [CLAUDE.md]\n"}))
		if mustProject(t, cfg, "alpha").Learn.On() {
			t.Error("On = true with enabled false")
		}
	})
	t.Run("LR-6_enabled_without_paths_loads", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "learn:\n  enabled: true\n"}))
		l := mustProject(t, cfg, "alpha").Learn
		if !l.On() || len(l.AllowedPaths) != 0 {
			t.Errorf("Learn = %+v, want on without paths", l)
		}
	})
	t.Run("LR-1_learn_is_live", func(t *testing.T) {
		if got := projectClasses["learn"]; got != ClassLive {
			t.Errorf("class = %v, want %v", got, ClassLive)
		}
	})
	for _, tc := range []struct{ name, yaml string }{
		{"LR-7_a_workflow_dir_is_refused", "learn:\n  allowed_paths: [.github/workflows/]\n"},
		{"LR-7_a_glob_over_workflows_is_refused", "learn:\n  allowed_paths: [.github/**]\n"},
		{"LR-7_everything_is_refused", "learn:\n  allowed_paths: [\"**\"]\n"},
		{"LR-7_a_ci_guard_script_is_refused", "learn:\n  allowed_paths: [scripts/check-coverage.sh]\n"},
		{"LR-24_the_Makefile_is_refused", "learn:\n  allowed_paths: [Makefile]\n"},
		{"LR-24_golangci_is_refused", "learn:\n  allowed_paths: [.golangci.yml]\n"},
		{"LR-24_worker_settings_are_refused", "learn:\n  allowed_paths: [.claude/settings.json]\n"},
		{"LR-24_local_worker_settings_are_refused", "learn:\n  allowed_paths: [.claude/settings.local.json]\n"},
		{"LR-24_hooks_are_refused", "learn:\n  allowed_paths: [.claude/hooks/]\n"},
		{"LR-24_the_review_skill_is_refused", "learn:\n  allowed_paths: [.claude/skills/pr-review/]\n"},
		{"LR-24_all_skills_are_refused", "learn:\n  allowed_paths: [.claude/skills/]\n"},
		{"LR-24_a_markdown_glob_over_shared_is_refused", "learn:\n  allowed_paths: [\"shared/**/*.md\"]\n"},
		{"LR-24_any_SKILL_md_is_refused", "learn:\n  allowed_paths: [\"**/SKILL.md\"]\n"},
		{"LR-24_a_skills_md_glob_is_refused", "learn:\n  allowed_paths: [\".claude/skills/**/*.md\"]\n"},
		{"LR-24_a_per_skill_SKILL_md_glob_is_refused", "learn:\n  allowed_paths: [\".claude/skills/*/SKILL.md\"]\n"},
		{"LR-24_any_settings_json_is_refused", "learn:\n  allowed_paths: [\"**/settings.json\"]\n"},
		{"LR-24_the_review_overlay_is_refused", "learn:\n  allowed_paths: [.claude/overlay/pr-review.md]\n"},
		{"LR-24_shared_claude_is_refused", "learn:\n  allowed_paths: [shared/claude/x.md]\n"},
		{"LR-7_secrets_are_refused", "learn:\n  allowed_paths: [secrets/forge.token]\n"},
		{"LR-7_a_quality_guard_path_is_refused", qualityMirrorYAML + "  guard_paths: [.golangci.yml]\n" +
			"learn:\n  allowed_paths: [\"*.yml\"]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.yaml}))
			_, err := Load(dir)
			if !errors.Is(err, ErrLearnPath) || !strings.Contains(err.Error(), "learn.allowed_paths") {
				t.Errorf("Load = %v, want ErrLearnPath naming learn.allowed_paths", err)
			}
		})
	}
	for _, tc := range []struct{ name, yaml string }{
		{"LR-25_max_open_above_five_is_refused", "learn:\n  max_open: 6\n"},
		{"LR-25_max_open_zero_is_refused", "learn:\n  max_open: 0\n"},
		{"LR-26_max_per_week_above_twenty_is_refused", "learn:\n  max_per_week: 21\n"},
		{"LR-27_a_token_budget_below_a_million_is_refused", "learn:\n  max_tokens_per_week: 999999\n"},
		{"LR-1_threshold_below_two_is_refused", "learn:\n  threshold: 1\n"},
		{"LR-1_evidence_above_ten_is_refused", "learn:\n  evidence: 11\n"},
		{"LR-1_an_unknown_key_is_refused", "learn:\n  cooldown: 3h\n"},
		{"LR-7_an_absolute_path_is_refused", "learn:\n  allowed_paths: [/etc/passwd]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.yaml}))
			if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "learn") {
				t.Errorf("Load = %v, want an error naming learn", err)
			}
		})
	}
	t.Run("LR-24_the_error_names_the_entry_and_the_guarded_path", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "learn:\n  allowed_paths: [.claude/skills/]\n"}))
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), `".claude/skills/"`) ||
			!strings.Contains(err.Error(), `".claude/skills/pr-review/"`) {
			t.Errorf("Load = %v, want the entry and the guarded path named", err)
		}
	})
}
