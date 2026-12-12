package config

import (
	"strings"
	"testing"
)

func TestFixLaneSlots(t *testing.T) {
	t.Run("CH-24_fix_lane_slots_defaults_to_two", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").FixLaneSlots; got != 2 {
			t.Errorf("FixLaneSlots = %d, want 2", got)
		}
	})
	t.Run("CH-24_fix_lane_slots_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "fix_lane_slots: 3\n"}))
		if got := mustProject(t, cfg, "alpha").FixLaneSlots; got != 3 {
			t.Errorf("FixLaneSlots = %d, want 3", got)
		}
	})
	t.Run("CH-24_fix_lane_slots_below_one_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "fix_lane_slots: 0\n"}))
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "/fix_lane_slots") || !strings.Contains(err.Error(), "minimum") {
			t.Errorf("Load = %v, want a minimum error naming /fix_lane_slots", err)
		}
	})
}

func TestFixLintLines(t *testing.T) {
	t.Run("GH-65_fix_lint_lines_defaults_to_60", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").FixLintLines; got != 60 {
			t.Errorf("FixLintLines = %d, want 60", got)
		}
	})
	t.Run("GH-65_fix_lint_lines_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "fix_lint_lines: 10\n"}))
		if got := mustProject(t, cfg, "alpha").FixLintLines; got != 10 {
			t.Errorf("FixLintLines = %d, want 10", got)
		}
	})
	t.Run("GH-65_fix_lint_lines_below_one_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "fix_lint_lines: 0\n"}))
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "/fix_lint_lines") || !strings.Contains(err.Error(), "minimum") {
			t.Errorf("Load = %v, want a minimum error naming /fix_lint_lines", err)
		}
	})
}
