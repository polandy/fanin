package main

import (
	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

// placement lists every project's hosts and max_parallel in config order, one entry per host (SCENARIOS UI-9, LD-12).
func placement(cfg config.Config) []api.ProjectPlacement {
	out := make([]api.ProjectPlacement, 0, len(cfg.Projects))
	for _, p := range cfg.Projects {
		for _, h := range hostsOf(p) {
			out = append(out, api.ProjectPlacement{Project: p.Name, Host: h, MaxParallel: p.MaxParallel})
		}
	}
	return out
}

// hostsOf are the hosts p lists, its one host without a list.
func hostsOf(p config.Project) []string {
	if names := p.HostNames(); len(names) > 0 {
		return names
	}
	return []string{p.Host}
}
