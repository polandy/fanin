package config

import (
	"errors"
	"strings"
	"testing"
)

// TestPRRules covers SCENARIOS PH-9: pr_title_pattern and commit_trailers load and are validated.
func TestPRRules(t *testing.T) {
	t.Run("PH-9_valid_rules_load", func(t *testing.T) {
		yaml := alphaYAML + "pr_title_pattern: '^(feat|fix): .+ \\(#\\d+\\)$'\ncommit_trailers: [Spec, Refs]\n"
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: yaml}))
		p, _ := cfg.Project(projAlpha)
		if p.PRTitlePattern != `^(feat|fix): .+ \(#\d+\)$` || len(p.CommitTrailers) != 2 || p.CommitTrailers[1] != "Refs" {
			t.Errorf("rules = %q, %q, want the configured ones", p.PRTitlePattern, p.CommitTrailers)
		}
	})
	t.Run("PH-9_none_set_is_empty", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		p, _ := cfg.Project(projAlpha)
		if p.PRTitlePattern != "" || len(p.CommitTrailers) != 0 {
			t.Errorf("rules = %q, %q, want none", p.PRTitlePattern, p.CommitTrailers)
		}
	})
	for _, tc := range []struct {
		name, yaml string
		want       []string
	}{
		{"bad_regex", "pr_title_pattern: '(unclosed'\n", []string{"/pr_title_pattern", ruleRegexp}},
		{"empty_pattern", "pr_title_pattern: ''\n", []string{"/pr_title_pattern"}},
		{"bad_trailer_key", "commit_trailers: ['Spec: x']\n", []string{"/commit_trailers/0", ruleTrailerKey}},
		{"empty_trailers", "commit_trailers: []\n", []string{"/commit_trailers"}},
		{"duplicate_trailer", "commit_trailers: [Spec, spec]\n", []string{"/commit_trailers/1", ruleTrailerKey}},
	} {
		t.Run("PH-9_rejects_"+tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.yaml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load: %v, want ErrInvalid", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}
