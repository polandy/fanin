package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
)

const (
	envGitea = "GITEA_TOKEN"
	envBlank = "BLANK_TOKEN"
)

// see SCENARIOS HL-1: set, unset and empty token_env, reported by forge name without the value.
func TestForgeTokens(t *testing.T) {
	cfg := config.Config{Forges: map[string]config.Forge{
		"gitea": {Kind: "gitea", TokenEnv: envGitea},
		"gh":    {Kind: "github", TokenEnv: "GH_TOKEN"},
		"blank": {Kind: "github", TokenEnv: envBlank},
	}}
	env := map[string]string{envGitea: "s3cret", envBlank: ""}
	got := forgeTokens(cfg, func(k string) string { return env[k] })()
	want := []wire.ForgeToken{{Forge: "blank", Env: envBlank}, {Forge: "gh", Env: "GH_TOKEN"},
		{Forge: "gitea", Env: envGitea, Set: true}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("forgeTokens (-want +got):\n%s", diff)
	}
}
