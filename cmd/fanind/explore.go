package main

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/explore"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/store"
)

// ExploreDir is the directory next to the store that holds the run directories of explore runs.
const ExploreDir = "explore"

// loopExplore names the explore scheduler loop.
const loopExplore = "explore"

// startExplore runs the explore scheduler of the projects with an explore block until the returned stop, which
// waits for it; no such project starts nothing.
func startExplore(ctx context.Context, cfg config.Config, st *store.Store, log *slog.Logger, d deps) func() {
	has := false
	for _, p := range cfg.Projects {
		has = has || p.Explore != nil
	}
	if !has {
		return func() {}
	}
	var run runtime.Runner = exec.Runner{Secrets: d.secrets}
	if d.runner != nil {
		run = d.runner
	}
	r := &explore.Runner{Runner: run, Store: st, Clock: d.clock, Locks: &explore.HostLocks{},
		ArtifactRoot: filepath.Join(filepath.Dir(cfg.Store), ExploreDir), Log: log}
	s := &explore.Scheduler{Config: cfg, Store: st, Clock: d.clock, Log: log,
		Start: func(c context.Context, project string) {
			for _, p := range cfg.Projects {
				if p.Name != project || p.Explore == nil {
					continue
				}
				if _, err := r.Run(c, explore.Target{Project: p.Name, Host: p.Host, Dir: p.Path, Explore: *p.Explore}); err != nil {
					log.ErrorContext(c, "explore: run failed", "project", p.Name, "err", err)
				}
			}
		}}
	loopCtx, cancel := context.WithCancel(ctx)
	done := d.loops.Go(loopCtx, loopExplore, s.Run)
	log.Info("fanind: explore scheduler running")
	return func() {
		cancel()
		<-done
	}
}
