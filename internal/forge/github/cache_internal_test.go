package github

import (
	"testing"
	"time"
)

func TestCountKeyGH37(t *testing.T) {
	cases := map[string][]string{
		"gh api repos/{repo}/pulls/{n}/files":          {"gh", cmdAPI, "--paginate", "repos/a/b/pulls/42/files", "--jq", ".[].filename"},
		"gh api repos/{repo}/compare/{range}":          {"gh", cmdAPI, "repos/a/b/compare/abc...main"},
		"gh api repos/{repo}/git/ref/heads/{ref}":      {"gh", cmdAPI, "repos/a/b/git/ref/heads/feat/x"},
		"gh api repos/{repo}/commits/{sha}/check-runs": {"gh", cmdAPI, "-H", "Accept: x", "repos/a/b/commits/abc1234def/check-runs?per_page=100"},
		"gh api graphql": {"gh", cmdAPI, "graphql", "-f", "query=x"},
		"gh api":         {"gh", cmdAPI, "--method", "PUT"},
		"gh pr view":     {"gh", "pr", "view", "42"},
	}
	for want, argv := range cases {
		if got := countKey(argv); got != want {
			t.Errorf("countKey(%v) = %q, want %q", argv, got, want)
		}
	}
}

func TestRandomJitterGH96(t *testing.T) {
	if got := randomJitter(0); got != 0 {
		t.Errorf("randomJitter(0) = %v, want 0", got)
	}
	if got := randomJitter(time.Second); got < 0 || got >= time.Second {
		t.Errorf("randomJitter(1s) = %v, want [0, 1s)", got)
	}
}

func TestRetryAfterGH96(t *testing.T) {
	if _, ok := retryAfter("retry-after: 99999999999999999999"); ok {
		t.Error("an overflowing retry-after was read")
	}
	if !secondaryLimit("HTTP 429") || secondaryLimit("HTTP 429\nx-ratelimit-remaining: 0") {
		t.Error("a bare 429 is secondary, one with no points left is primary")
	}
}
