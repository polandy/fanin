package main

import (
	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

// placement lists every project's host and max_parallel in config order (SCENARIOS UI-9).
func placement(cfg config.Config) []api.ProjectPlacement {
	out := make([]api.ProjectPlacement, 0, len(cfg.Projects))
	for _, p := range cfg.Projects {
		out = append(out, api.ProjectPlacement{Project: p.Name, Host: p.Host, MaxParallel: p.MaxParallel})
	}
	return out
}
