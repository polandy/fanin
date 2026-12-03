package main

import (
	"maps"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
)

// forgeTokens reports, by forge name, whether each token_env is set; the values are never read out.
func forgeTokens(cfg config.Config, getenv func(string) string) func() []wire.ForgeToken {
	return func() []wire.ForgeToken {
		out := make([]wire.ForgeToken, 0, len(cfg.Forges))
		for _, name := range slices.Sorted(maps.Keys(cfg.Forges)) {
			env := cfg.Forges[name].TokenEnv
			out = append(out, wire.ForgeToken{Forge: name, Env: env, Set: getenv(env) != ""})
		}
		return out
	}
}
