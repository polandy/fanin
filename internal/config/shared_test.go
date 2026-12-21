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

func TestDefaultAllowedPathsIN23(t *testing.T) {
	t.Run("IN-23_the_default_is_read_from_the_project_and_is_live", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "default_allowed_paths: [internal/fetch/, docs/user/]\n"}))
		want := []string{"internal/fetch/", "docs/user/"}
		if diff := cmp.Diff(want, mustProject(t, cfg, "alpha").DefaultAllowedPaths); diff != "" {
			t.Errorf("DefaultAllowedPaths (-want +got):\n%s", diff)
		}
		if got := projectClasses["default_allowed_paths"]; got != ClassLive {
			t.Errorf("class = %v, want %v", got, ClassLive)
		}
	})
	t.Run("IN-23_no_default_means_none", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").DefaultAllowedPaths; len(got) != 0 {
			t.Errorf("DefaultAllowedPaths = %v, want none", got)
		}
	})
	for _, bad := range []string{"/abs/path", "../up", "a/[b"} {
		t.Run("IN-23_refuses_"+bad, func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "default_allowed_paths: [\"" + bad + "\"]\n"}))
			if _, err := Load(dir); err == nil {
				t.Error("Load = nil, want an error for the invalid scope entry")
			}
		})
	}
}
