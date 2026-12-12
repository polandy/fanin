package config

import (
	"strings"
	"testing"
)

func TestScopeAutoWiden(t *testing.T) {
	t.Run("SC-5_scope_auto_widen_defaults_to_true", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if !mustProject(t, cfg, "alpha").ScopeAutoWiden {
			t.Error("ScopeAutoWiden = false, want true by default")
		}
	})
	t.Run("SC-5_scope_auto_widen_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "scope_auto_widen: false\n"}))
		if mustProject(t, cfg, "alpha").ScopeAutoWiden {
			t.Error("ScopeAutoWiden = true, want false as set")
		}
	})
	t.Run("SC-5_scope_auto_widen_must_be_a_boolean", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "scope_auto_widen: maybe\n"}))
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "scope_auto_widen") {
			t.Errorf("Load = %v, want an error naming scope_auto_widen", err)
		}
	})
	t.Run("SC-5_scope_auto_widen_is_live", func(t *testing.T) {
		if got := projectClasses["scope_auto_widen"]; got != ClassLive {
			t.Errorf("class = %v, want %v", got, ClassLive)
		}
	})
}
