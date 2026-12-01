package main

import (
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// prices is the config's price table for the snapshot's USD-eq (SCENARIOS OB-9).
func prices(cfg config.Config) map[string]model.Price {
	out := make(map[string]model.Price, len(cfg.Prices))
	for name, p := range cfg.Prices {
		out[name] = model.Price{Input: p.Input, CacheWrite: p.CacheWrite, CacheRead: p.CacheRead, Output: p.Output}
	}
	return out
}
