package main

import (
	"cmp"
	"maps"
	"os"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
)

// forgeTokens reports, by forge name, whether each token_env is set or token_file readable; the values are never read out.
func forgeTokens(cfg config.Config, getenv func(string) string) func() []wire.ForgeToken {
	return func() []wire.ForgeToken {
		out := make([]wire.ForgeToken, 0, len(cfg.Forges))
		for _, name := range slices.Sorted(maps.Keys(cfg.Forges)) {
			f := cfg.Forges[name]
			token, err := f.Token(getenv, os.ReadFile)
			out = append(out, wire.ForgeToken{Forge: name, Env: cmp.Or(f.TokenEnv, f.TokenFile), Set: err == nil && token != ""})
		}
		return out
	}
}
