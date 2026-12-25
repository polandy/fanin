package config

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestAutoAnswerMovedKey(t *testing.T) {
	t.Run("AU-21_no_autonomy_key_exists", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "autonomy: {policy: ask}\n"}))
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "autonomy") {
			t.Errorf("Load = %v, want an unknown key error naming autonomy", err)
		}
	})
	t.Run("AU-22_any_value_loads", func(t *testing.T) {
		for _, value := range []string{"false", "true", `"sometimes"`, "3", "[a]", "{a: b}", ""} {
			cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "auto_answer: " + value + "\n"}))
			if mustProject(t, cfg, "alpha").AutoAnswer == nil {
				t.Errorf("auto_answer: %s: the written entry is lost", value)
			}
		}
	})
	t.Run("AU-22_an_unset_key_is_no_entry", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if got := mustProject(t, cfg, "alpha").AutoAnswer; got != nil {
			t.Errorf("AutoAnswer = %v, want nil", got.Value)
		}
		if w := strings.Join(cfg.Warnings(), "\n"); strings.Contains(w, "auto_answer") {
			t.Errorf("warnings name an unset key: %q", w)
		}
	})
	t.Run("AU-22_a_written_key_warns_with_one_sentence_per_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "auto_answer: nope\n"}))
		want := []string{"the auto_answer entry of project alpha has no effect and can be deleted: " +
			"the autonomy policy is kept in fanin ('fanin autonomy')"}
		if d := cmp.Diff(want, cfg.MovedKeys()); d != "" {
			t.Errorf("MovedKeys (-want +got):\n%s", d)
		}
		if w := strings.Join(cfg.Warnings(), "\n"); !strings.Contains(w, want[0]) {
			t.Errorf("warnings = %q, want the sentence", w)
		}
	})
	t.Run("AU-22_a_change_of_the_key_is_no_change_at_a_reload", func(t *testing.T) {
		before, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "auto_answer: true\n"}))
		after, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "auto_answer: false\n"}))
		after.Dir, after.Store = before.Dir, before.Store
		if d := Diff(before, after); len(d) != 0 {
			t.Errorf("Diff = %v, want none", d)
		}
	})
	t.Run("AU-22_effective_notes_no_effect", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "auto_answer: false\n"}))
		eff, err := cfg.Effective("alpha", fakeSecrets{})
		if err != nil {
			t.Fatal(err)
		}
		x, err := cfg.Explain(eff)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := x.WriteYAML(&out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "auto_answer: false # projects/alpha.yaml:") ||
			!strings.Contains(out.String(), "(no effect)") {
			t.Errorf("effective:\n%s", out.String())
		}
	})
}
