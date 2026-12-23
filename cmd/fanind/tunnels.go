package main

import (
	"cmp"
	"context"
	"log/slog"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosttunnel"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// tunnelHosts names each remote worker host of cfg's loop: fanin projects once, sorted by name (RH-13).
func tunnelHosts(cfg config.Config) []hosttunnel.Host {
	seen := map[string]bool{}
	var out []hosttunnel.Host
	for _, p := range cfg.Projects {
		h, ok := cfg.Hosts[p.Host]
		if p.Loop != config.LoopFanin || p.Host == config.HostLocal || !ok || h.TunnelPort == 0 || seen[p.Host] {
			continue
		}
		seen[p.Host] = true
		out = append(out, hosttunnel.Host{Name: p.Host, Address: h.Address, Port: h.TunnelPort,
			ControlPath: controlPath(cfg, h)})
	}
	slices.SortFunc(out, func(a, b hosttunnel.Host) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// startTunnels starts a reverse tunnel to addr per worker host; they outlive ctx until the returned Stop.
func startTunnels(ctx context.Context, cfg config.Config, addr string, log *slog.Logger, d deps) *hosttunnel.Supervisor {
	s := hosttunnel.New(addr, tunnelHosts(cfg), hosttunnel.Deps{Streamer: exec.Streamer{Log: log, Secrets: d.secrets},
		Runner: runnerOf(d), Clock: d.clock, Log: log})
	s.Start(ctx)
	return s
}
