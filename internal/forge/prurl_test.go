package forge_test

import (
	"testing"

	"github.com/polandy/fanin/internal/forge"
)

// TestPRURL builds the web link of a PR from the forge's base URL (see SCENARIOS UI-11).
func TestPRURL(t *testing.T) {
	cases := []struct {
		name       string
		kind       forge.Kind
		base, repo string
		pr         int
		want       string
	}{
		{"UI-11_GitHub_without_a_url_is_github_com", forge.KindGitHub, "", "o/r", 42, "https://github.com/o/r/pull/42"},
		{"UI-11_GitHub_with_its_own_url", forge.KindGitHub, "https://ghe.example/", "o/r", 7, "https://ghe.example/o/r/pull/7"},
		{"UI-11_Gitea_links_its_pulls", forge.KindGitea, "https://git.example.com", "o/r", 3, "https://git.example.com/o/r/pulls/3"},
		{"UI-11_a_forge_without_a_base_URL_has_no_link", forge.KindGitea, "", "o/r", 3, ""},
		{"UI-11_no_repo_no_link", forge.KindGitHub, "", "", 42, ""},
		{"UI-11_no_PR_number_no_link", forge.KindGitHub, "", "o/r", 0, ""},
		{"UI-11_an_unknown_kind_has_no_link", forge.Kind("svn"), "https://x.example", "o/r", 1, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := forge.PRURL(tc.kind, tc.base, tc.repo, tc.pr); got != tc.want {
				t.Errorf("PRURL(%q, %q, %q, %d) = %q, want %q", tc.kind, tc.base, tc.repo, tc.pr, got, tc.want)
			}
		})
	}
}
