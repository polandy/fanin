package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	companionSchema = "scope_companions:\n  - {when: internal/config/**, allow: config/schema/**}\n"
	ownerListKey    = "gate:\n  owner_paths_file: .fanin/owner-paths\n"
)

// checkoutWith is a checkout whose owner-path list is body.
func checkoutWith(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".fanin"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".fanin", "owner-paths"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// see SCENARIOS SC-37
func TestScopeCompanionsSC37(t *testing.T) {
	load := func(t *testing.T, alpha string) (Config, error) {
		t.Helper()
		return Load(writeTree(t, with(map[string]string{fileAlpha: alpha})))
	}
	t.Run("SC-37_rules_are_read_from_the_project_and_are_live", func(t *testing.T) {
		cfg, err := load(t, alphaYAML+companionSchema)
		if err != nil {
			t.Fatal(err)
		}
		want := []ScopeCompanion{{When: "internal/config/**", Allow: "config/schema/**"}}
		if d := cmp.Diff(want, mustProject(t, cfg, "alpha").ScopeCompanions); d != "" {
			t.Errorf("ScopeCompanions (-want +got):\n%s", d)
		}
		if got := mustProject(t, cfg, "beta").ScopeCompanions; len(got) != 0 {
			t.Errorf("beta ScopeCompanions = %v, want none", got)
		}
		if got := projectClasses["scope_companions"]; got != ClassLive {
			t.Errorf("class = %v, want %v", got, ClassLive)
		}
	})
	for _, tc := range []struct{ name, glob, extra string }{
		{"a_workflow_directory", ".github/workflows/**", ""},
		{"claude_config", ".claude/**", ""},
		{"a_check_script", "scripts/*", ""},
		{"any_directory", "**/*_test.go", ""},
		{"secrets", "secrets/x.yaml", ""},
		{"a_guard_path", "quality/*.json", qualityMirrorYAML + "  guard_paths: [quality/baseline.json]\n"},
		{"the_owner_path_list_itself", ".fanin/**", ownerListKey},
		{"an_absolute_glob", "/etc/**", ""},
		{"a_brace_group", "docs/{a,b}.md", ""},
	} {
		t.Run("SC-37_refuses_an_allow_glob_that_can_reach_"+tc.name, func(t *testing.T) {
			_, err := load(t, alphaYAML+tc.extra+"scope_companions:\n  - {when: internal/**, allow: \""+tc.glob+"\"}\n")
			if !errors.Is(err, ErrCompanion) {
				t.Fatalf("Load = %v, want ErrCompanion", err)
			}
			for _, want := range []string{"scope_companions[0].allow", tc.glob} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q, want it to name %q", err, want)
				}
			}
		})
	}
	t.Run("SC-37_the_owner_path_list_of_the_checkout", func(t *testing.T) {
		alpha := func(dir string) string {
			return strings.Replace(alphaYAML, "/path/to/alpha", dir, 1) + ownerListKey + companionSchema
		}
		_, err := load(t, alpha(checkoutWith(t, "# guard code\n\nconfig/schema/settings.schema.json\n")))
		if !errors.Is(err, ErrCompanion) || !strings.Contains(err.Error(), "settings.schema.json") {
			t.Errorf("Load with a listed schema file = %v, want ErrCompanion naming it", err)
		}
		if _, err := load(t, alpha(checkoutWith(t, "internal/gate/\n"))); err != nil {
			t.Errorf("Load with an unrelated list = %v, want nil", err)
		}
		if _, err := load(t, alpha(t.TempDir())); err != nil {
			t.Errorf("Load without the file in the checkout = %v, want nil", err)
		}
		broken := t.TempDir()
		if err := os.MkdirAll(filepath.Join(broken, ".fanin", "owner-paths"), 0o750); err != nil {
			t.Fatal(err)
		}
		if _, err := load(t, alpha(broken)); err == nil {
			t.Error("Load with an unreadable list = nil, want an error")
		}
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := load(t, alpha(file)); err == nil {
			t.Error("Load with a file as the checkout = nil, want an error")
		}
	})
}

// see SCENARIOS QL-48
func TestScopeCompanionsQL48(t *testing.T) {
	load := func(t *testing.T, list, allow string) error {
		t.Helper()
		alpha := strings.Replace(alphaYAML, "/path/to/alpha", checkoutWith(t, list), 1) + ownerListKey +
			"scope_companions:\n  - {when: internal/**, allow: \"" + allow + "\"}\n"
		_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alpha})))
		return err
	}
	const list = "internal/gate/\n[checkable]\ndocs/\n"
	t.Run("QL-48_a_companion_rule_may_not_reach_a_checkable_path_either", func(t *testing.T) {
		err := load(t, list, "docs/**")
		if !errors.Is(err, ErrCompanion) || !strings.Contains(err.Error(), `"docs/"`) {
			t.Errorf("Load = %v, want ErrCompanion naming docs/", err)
		}
	})
	t.Run("QL-48_the_section_line_is_no_guarded_path", func(t *testing.T) {
		// Read as a glob, [checkable] would match the file "a".
		if err := load(t, list, "a"); err != nil {
			t.Errorf("Load = %v, want nil", err)
		}
	})
}
