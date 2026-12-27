package config

import (
	"slices"
	"strings"
	"testing"
)

// see SCENARIOS CH-124
func TestBacklogPull(t *testing.T) {
	t.Run("CH-124_backlog_pull_defaults_to_off", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").BacklogPull; got != BacklogPullOff {
			t.Errorf("BacklogPull = %q, want %q", got, BacklogPullOff)
		}
	})
	for _, want := range []string{BacklogPullOff, BacklogPullFixes} {
		t.Run("CH-124_backlog_pull_"+want+"_is_read_from_the_project", func(t *testing.T) {
			cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "backlog_pull: \"" + want + "\"\n"}))
			if got := mustProject(t, cfg, "alpha").BacklogPull; got != want {
				t.Errorf("BacklogPull = %q, want %q", got, want)
			}
		})
	}
	for _, bad := range []string{"all", "true", "Fixes"} {
		t.Run("CH-124_backlog_pull_"+bad+"_is_refused_by_its_key", func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "backlog_pull: " + bad + "\n"}))
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), "backlog_pull") {
				t.Errorf("Load = %v, want an error naming backlog_pull", err)
			}
		})
	}
	t.Run("CH-124_backlog_pull_is_live", func(t *testing.T) {
		if got := projectClasses["backlog_pull"]; got != ClassLive {
			t.Errorf("class of backlog_pull = %v, want %v", got, ClassLive)
		}
		old, _ := mustLoad(t, with(nil))
		next, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "backlog_pull: fixes\n"}))
		want := Change{Key: "projects.alpha.backlog_pull", Class: ClassLive}
		if got := Diff(old, next); !slices.Contains(got, want) {
			t.Errorf("Diff = %+v, want %+v in it", got, want)
		}
	})
}
