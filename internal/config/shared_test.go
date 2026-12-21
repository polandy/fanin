package config

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestScopeSharedPathsSC34(t *testing.T) {
	t.Run("SC-34_shared_paths_are_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
			"scope_shared_paths: [scripts/scenario-open.txt, quality/baseline.json]\n"}))
		want := []string{"scripts/scenario-open.txt", "quality/baseline.json"}
		if diff := cmp.Diff(want, mustProject(t, cfg, "alpha").ScopeSharedPaths); diff != "" {
			t.Errorf("ScopeSharedPaths (-want +got):\n%s", diff)
		}
	})
	t.Run("SC-34_shared_paths_default_to_none", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").ScopeSharedPaths; len(got) != 0 {
			t.Errorf("ScopeSharedPaths = %v, want none", got)
		}
	})
	t.Run("SC-34_shared_paths_are_live", func(t *testing.T) {
		if got := projectClasses["scope_shared_paths"]; got != ClassLive {
			t.Errorf("class = %v, want %v", got, ClassLive)
		}
	})
	for _, bad := range []string{"quality/**", "quality/", ".github/workflows/ci.yml", "scripts/check-x.sh",
		"secrets/key.txt"} {
		t.Run("SC-34_refuses_"+bad, func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "scope_shared_paths: [\"" + bad + "\"]\n"}))
			if _, err := Load(dir); !errors.Is(err, ErrSharedPath) {
				t.Errorf("Load = %v, want ErrSharedPath", err)
			}
		})
	}
}
