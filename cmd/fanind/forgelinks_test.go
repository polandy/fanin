package main

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
)

// see SCENARIOS UI-29: the links come from the project's forge; the repo is the verdict's, else read once from origin.
func TestForgeLinks(t *testing.T) {
	cfg := config.Config{
		Forges: map[string]config.Forge{
			"gh1":   {Kind: config.ForgeGitHub, TokenEnv: "HUB_TOKEN"},
			"nourl": {Kind: config.ForgeGitea, TokenEnv: "NOURL_TOKEN"},
		},
		Projects: []config.Project{{Name: "a", Forge: "gh1"}, {Name: "c", Forge: "nourl"}, {Name: "d", Forge: "missing"}},
	}
	reads := 0
	origin := func(_ context.Context, p config.Project) (string, error) {
		reads++
		if p.Name == "bad" {
			return "", errors.New("no origin")
		}
		return "x/origin", nil
	}
	links := forgeLinks(cfg, origin)
	ctx := context.Background()
	if got := links(ctx, "a", "o/r").PR(3); got != "https://github.com/o/r/pull/3" {
		t.Errorf("UI-29 verdict repo: PR link = %q", got)
	}
	if reads != 0 {
		t.Errorf("UI-29 origin read %d times with a verdict repo, want 0", reads)
	}
	for range 2 {
		if got := links(ctx, "a", "").Commit("abc1234"); got != "https://github.com/x/origin/commit/abc1234" {
			t.Errorf("UI-29 origin repo: commit link = %q", got)
		}
	}
	if reads != 1 {
		t.Errorf("UI-29 origin read %d times for two calls, want once", reads)
	}
	for _, project := range []string{"c", "d", "zz"} {
		if links(ctx, project, "o/r").Valid() {
			t.Errorf("UI-29 project %q linked, want plain text", project)
		}
	}
}
