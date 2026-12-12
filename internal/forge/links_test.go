package forge_test

import (
	"testing"

	"github.com/polandy/fanin/internal/forge"
)

// TestLinks builds the web URLs of a project's forge per kind (see SCENARIOS UI-29).
func TestLinks(t *testing.T) {
	const sha = "0123abc"
	cases := []struct {
		name                      string
		kind                      forge.Kind
		base, repo                string
		pr, commit, branch, check string
	}{
		{"UI-29_GitHub_without_a_url_is_github_com", forge.KindGitHub, "", prRepo,
			"https://github.com/o/r/pull/7", "https://github.com/o/r/commit/0123abc",
			"https://github.com/o/r/tree/feat/a%20b", "https://github.com/o/r/actions/runs/99"},
		{"UI-29_GitHub_with_its_own_url", forge.KindGitHub, "https://ghe.example/", prRepo,
			"https://ghe.example/o/r/pull/7", "https://ghe.example/o/r/commit/0123abc",
			"https://ghe.example/o/r/tree/feat/a%20b", "https://ghe.example/o/r/actions/runs/99"},
		{"UI-29_Gitea_uses_its_own_paths", forge.KindGitea, "https://gitea.example.org", prRepo,
			"https://gitea.example.org/o/r/pulls/7", "https://gitea.example.org/o/r/commit/0123abc",
			"https://gitea.example.org/o/r/src/branch/feat/a%20b", "https://gitea.example.org/o/r/actions/runs/99"},
		{"UI-29_Gitea_without_a_url_has_no_links", forge.KindGitea, "", prRepo, "", "", "", ""},
		{"UI-29_no_repo_has_no_links", forge.KindGitHub, "", "", "", "", "", ""},
		{"UI-29_unknown_kind_has_no_links", forge.Kind("svn"), "https://x.example", prRepo, "", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := forge.NewLinks(tc.kind, tc.base, tc.repo)
			if got := l.PR(7); got != tc.pr {
				t.Errorf("PR(7) = %q, want %q", got, tc.pr)
			}
			if got := l.Commit(sha); got != tc.commit {
				t.Errorf("Commit(%q) = %q, want %q", sha, got, tc.commit)
			}
			if got := l.Branch("feat/a b"); got != tc.branch {
				t.Errorf("Branch = %q, want %q", got, tc.branch)
			}
			if got := l.Run(99); got != tc.check {
				t.Errorf("Run(99) = %q, want %q", got, tc.check)
			}
			if l.Valid() != (tc.pr != "") {
				t.Errorf("Valid() = %v with PR link %q", l.Valid(), tc.pr)
			}
		})
	}
	t.Run("UI-29_an_empty_value_has_no_link", func(t *testing.T) {
		l := forge.NewLinks(forge.KindGitHub, "", prRepo)
		if l.Commit("") != "" || l.Branch("") != "" || l.PR(0) != "" || l.Run(0) != "" {
			t.Errorf("empty values linked: %q %q %q %q", l.Commit(""), l.Branch(""), l.PR(0), l.Run(0))
		}
	})
}
