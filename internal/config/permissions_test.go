package config

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestPermissionsAllow(t *testing.T) {
	t.Run("PM-1_global_default_allowlist_reaches_a_project_without_one", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		p, _ := cfg.Project("alpha")
		if len(p.Permissions.Allow) == 0 {
			t.Fatal("alpha has an empty allowlist, want the schema default")
		}
		if slices.Contains(p.Permissions.Allow, "Bash") {
			t.Errorf("default allowlist %q holds a blanket Bash entry", p.Permissions.Allow)
		}
	})
	t.Run("PM-1_project_allowlist_replaces_the_default", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
			"permissions:\n  allow:\n    - Bash(make lint*)\n    - Read\n"}))
		p, _ := cfg.Project("alpha")
		if want := []string{"Bash(make lint*)", "Read"}; !slices.Equal(p.Permissions.Allow, want) {
			t.Errorf("allow = %q, want %q", p.Permissions.Allow, want)
		}
		beta, _ := cfg.Project("beta")
		if slices.Contains(beta.Permissions.Allow, "Bash(make lint*)") {
			t.Errorf("beta allow = %q leaked alpha's entry", beta.Permissions.Allow)
		}
	})
	t.Run("PM-1_defaults_allowlist_applies_to_every_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML +
			"  permissions:\n    allow: [Glob]\n"}))
		p, _ := cfg.Project("beta")
		if want := []string{"Glob"}; !slices.Equal(p.Permissions.Allow, want) {
			t.Errorf("allow = %q, want %q", p.Permissions.Allow, want)
		}
	})
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"PM-1_blanket_bash_is_refused", "permissions:\n  allow: [\"Bash(*)\"]\n", []string{"/permissions/allow/0", ruleAllowRule}},
		{"PM-1_bare_bash_is_refused", "permissions:\n  allow: [Bash]\n", []string{"/permissions/allow/0", ruleAllowRule}},
		{"PM-1_malformed_entry_is_refused", "permissions:\n  allow: [\"Read\", \"Bash(git\"]\n",
			[]string{"/permissions/allow/1", ruleAllowRule}},
		{"PM-1_unknown_permissions_key", "permissions:\n  ask: [Read]\n", []string{"/permissions", "ask"}},
		{"PM-1_allow_is_a_list", "permissions:\n  allow: Read\n", []string{"/permissions/allow"}},
		{"PM-1_duplicate_entries", "permissions:\n  allow: [Read, Read]\n", []string{"/permissions/allow"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.body})))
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
