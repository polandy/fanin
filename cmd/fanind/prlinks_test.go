package main

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
)

// prRepo is the forge repo of the linked PRs.
const prRepo = "o/r"

// see SCENARIOS UI-11: the PR link comes from the project's forge; no base URL or no forge leaves it empty.
func TestPRLinks(t *testing.T) {
	cfg := config.Config{
		Forges: map[string]config.Forge{
			"hub":  {Kind: config.ForgeGitHub, TokenEnv: "GH_TOKEN"},
			"tea":  {Kind: config.ForgeGitea, URL: "https://git.example.com/", TokenEnv: "TEA_TOKEN"},
			"bare": {Kind: config.ForgeGitea, TokenEnv: "BARE_TOKEN"},
		},
		Projects: []config.Project{{Name: "a", Forge: "hub"}, {Name: "b", Forge: "tea"}, {Name: "c", Forge: "bare"},
			{Name: "d", Forge: "missing"}},
	}
	for _, tc := range []struct{ name, project, repo, want string }{
		{"UI-11_GitHub_project", "a", prRepo, "https://github.com/o/r/pull/42"},
		{"UI-11_Gitea_project", "b", prRepo, "https://git.example.com/o/r/pulls/42"},
		{"UI-11_forge_without_a_base_URL", "c", prRepo, ""},
		{"UI-11_unknown_forge", "d", prRepo, ""},
		{"UI-11_unknown_project", "zz", prRepo, ""},
		{"UI-11_no_repo", "a", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := prLinks(cfg)(tc.project, tc.repo, 42); got != tc.want {
				t.Errorf("prLinks(%q, %q, 42) = %q, want %q", tc.project, tc.repo, got, tc.want)
			}
		})
	}
}
