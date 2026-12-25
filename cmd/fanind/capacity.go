package main

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// capacityOf lists the slots of every host the config names, local first: the sum of max_parallel of the projects
// that list it, as each host of a project can get all its workers. fanind has no reachability probe, so every host is recorded as reachable.
func capacityOf(cfg config.Config) []model.HostCapacity {
	slots := map[string]int{config.HostLocal: 0}
	for name := range cfg.Hosts {
		slots[name] = 0
	}
	for _, p := range cfg.Projects {
		for _, h := range hostsOf(p) {
			slots[h] += p.MaxParallel
		}
	}
	hosts := make([]string, 0, len(slots))
	for h := range slots {
		hosts = append(hosts, h)
	}
	slices.SortFunc(hosts, func(a, b string) int {
		if (a == config.HostLocal) != (b == config.HostLocal) {
			if a == config.HostLocal {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	out := make([]model.HostCapacity, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, model.HostCapacity{Host: h, Slots: slots[h], Reachable: true})
	}
	return out
}

// recordCapacity appends a capacity_changed event for each host whose slots differ from the last record (SF-12).
func recordCapacity(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger) error {
	n, err := st.RecordCapacity(ctx, capacityOf(cfg))
	if err != nil {
		return fmt.Errorf("record the host capacity: %w", err)
	}
	if n > 0 {
		log.InfoContext(ctx, "fanind: host capacity changed", "hosts", n)
	}
	return nil
}
