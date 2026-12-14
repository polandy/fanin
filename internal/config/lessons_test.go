package config

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

func TestLessons(t *testing.T) {
	t.Run("RC-2_defaults_are_seven_days_and_five_causes", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		got := mustProject(t, cfg, "alpha").Lessons
		if got.Window.Std() != 7*24*time.Hour || got.Max != 5 || len(got.Lines) != 0 {
			t.Errorf("Lessons = %+v, want window 168h, max 5, no lines", got)
		}
	})
	t.Run("RC-11_memory_budget_defaults_to_1500_and_takes_an_override", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").Lessons.MemoryChars; got != 1500 {
			t.Errorf("default memory_chars = %d, want 1500", got)
		}
		cfg, _ = mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "lessons:\n  memory_chars: 0\n"}))
		if got := mustProject(t, cfg, "alpha").Lessons.MemoryChars; got != 0 {
			t.Errorf("memory_chars = %d, want 0 (memory off)", got)
		}
	})
	t.Run("RC-3_project_overrides_window_max_and_a_line", func(t *testing.T) {
		const own = "Run `make lint-fix` before every commit, because our linter config is strict."
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
			"lessons:\n  window: 72h\n  max: 3\n  lines:\n    lint: \"" + own + "\"\n"}))
		got := mustProject(t, cfg, "alpha").Lessons
		want := Lessons{Window: Duration(72 * time.Hour), Max: 3, MemoryChars: 1500, Lines: map[string]string{"lint": own}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Lessons (-want +got):\n%s", diff)
		}
	})
	for _, tc := range []struct{ name, yaml string }{
		{"RC-3_a_line_for_infra_is_refused", "lessons:\n  lines:\n    infra: \"Retry the run.\"\n"},
		{"RC-3_a_line_for_an_unknown_cause_is_refused", "lessons:\n  lines:\n    flaky: \"Fix it.\"\n"},
		{"RC-3_an_empty_line_is_refused", "lessons:\n  lines:\n    lint: \"\"\n"},
		{"RC-3_a_multi_line_override_is_refused", "lessons:\n  lines:\n    lint: \"one\\ntwo\"\n"},
		{"RC-5_max_above_the_cap_is_refused", "lessons:\n  max: 9\n"},
		{"RC-11_a_negative_memory_budget_is_refused", "lessons:\n  memory_chars: -1\n"},
		{"RC-11_a_memory_budget_above_the_cap_is_refused", "lessons:\n  memory_chars: 16001\n"},
		{"RC-2_an_unknown_key_is_refused", "lessons:\n  depth: 3\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.yaml}))
			if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "lessons") {
				t.Errorf("Load = %v, want an error naming lessons", err)
			}
		})
	}
	t.Run("RC-3_every_lesson_cause_takes_an_override", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("lessons:\n  lines:\n")
		for _, c := range model.LessonCauses {
			b.WriteString("    " + string(c) + ": \"Do it right, because CI says so.\"\n")
		}
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + b.String()}))
		if got := len(mustProject(t, cfg, "alpha").Lessons.Lines); got != len(model.LessonCauses) {
			t.Errorf("lines = %d, want one per lesson cause (%d)", got, len(model.LessonCauses))
		}
	})
	t.Run("RC-2_lessons_are_live", func(t *testing.T) {
		if got := projectClasses["lessons"]; got != ClassLive {
			t.Errorf("class = %v, want %v", got, ClassLive)
		}
	})
}
