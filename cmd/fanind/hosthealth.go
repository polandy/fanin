package main

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// healthHosts are the hosts fanind probes: each one it keeps a tunnel to (RH-28).
func healthHosts(cfg config.Config) []hosthealth.Host {
	var out []hosthealth.Host
	for _, h := range tunnelHosts(cfg) {
		out = append(out, hosthealth.Host{Name: h.Name, Address: h.Address, Port: h.Port, FaninPath: cfg.Hosts[h.Name].FaninPath,
			ControlPath: h.ControlPath, Disks: hostDisks(cfg, h.Name)})
	}
	return out
}

// hostDisks are the paths measured on host: its workdir, which this host has none of, and its projects' worktree dirs.
func hostDisks(cfg config.Config, host string) []string {
	var disks []string
	if dir := cfg.Hosts[host].Workdir; dir != "" {
		disks = append(disks, dir)
	}
	for _, p := range cfg.ProjectsOn(host) {
		disks = append(disks, path.Dir(p.OnHost(host).TreeRoot()))
	}
	slices.Sort(disks)
	return slices.Compact(disks)
}

// newHostHealth is the health monitor of cfg's worker hosts; it probes once started with the tunnels.
func newHostHealth(cfg config.Config, st *store.Store, log *slog.Logger, d deps) *hosthealth.Monitor {
	return hosthealth.New(healthHosts(cfg), healthDeps(st, log, d))
}

// healthDeps are the monitor's seams: this build and the host protocol numbers it serves (RH-41).
func healthDeps(st *store.Store, log *slog.Logger, d deps) hosthealth.Deps {
	hd := hosthealth.Deps{Runner: runnerOf(d), Clock: d.clock, Version: hosthealth.BuildVersion(),
		Protocol: faninmcp.Protocol, MinProtocol: faninmcp.MinProtocol, Record: recordHostState(st), Log: log}
	if d.loads != nil {
		hd.Loaded = probed(d.loads, d.checks)
	}
	return hd
}

// recordHostState appends one host_state event per change, which also wakes the scheduler (RH-28).
func recordHostState(st *store.Store) func(context.Context, hosthealth.Change) error {
	return func(ctx context.Context, c hosthealth.Change) error {
		detail := fmt.Sprintf("%s: %s -> %s", c.Host, c.From, c.To)
		if c.Cause != "" {
			detail += ": " + c.Cause
		}
		err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHostState, Detail: detail, Attrs: model.Attrs{
				model.AttrHost: c.Host, model.AttrHostWas: string(c.From), model.AttrHostState: string(c.To)}})
			return err
		})
		if err != nil {
			return fmt.Errorf("record the state %s of host %s: %w", c.To, c.Host, err)
		}
		return nil
	}
}

// probed gives what a probe of a host found to the load keeper and asks for the host's checks. The first platform of a
// host wakes the scheduler, whose tasks may wait for it.
func probed(loads *hostLoads, checks *hostChecks) func(context.Context, string, *hostload.Reading, bool) {
	return func(ctx context.Context, host string, load *hostload.Reading, answered bool) {
		wasOS, wasArch := loads.Platform(host)
		loads.Loaded(ctx, host, load, answered)
		if checks == nil {
			return
		}
		if os, arch := loads.Platform(host); os != wasOS || arch != wasArch {
			poke(checks.changed)
		}
		checks.Probed(host)
	}
}
