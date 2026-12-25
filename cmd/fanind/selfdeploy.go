package main

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/selfdeploy"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/version"
)

// startSelfDeploy triggers the deploy of fanind's own project after a merge when self_deploy is set (SCENARIOS
// DP-8); the returned func stops it. A fanind without its commit stamped logs why and triggers nothing.
func startSelfDeploy(ctx context.Context, cfg config.Config, st *store.Store, log *slog.Logger, d deps) func() {
	sd := cfg.SelfDeploy
	if sd == nil {
		return func() {}
	}
	dep, err := selfdeploy.New(selfdeploy.Deps{Project: sd.Project, Command: sd.Command, RetryAfter: sd.RetryAfter.Std(), MinInterval: sd.MinInterval.Std(),
		Store: st, Runner: runnerOf(d), Clock: d.clock, Running: version.CommitID(),
		StateDir: filepath.Join(filepath.Dir(cfg.Store), StateDir), Drain: d.drain, Log: log})
	if err != nil {
		log.Error("fanind: self-deploy is off", "project", sd.Project, "err", err)
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := d.loops.Go(ctx, loopSelfDeploy, dep.Run)
	log.Info("fanind: self-deploy running", "project", sd.Project, "commit", version.CommitID())
	return func() {
		cancel()
		<-done
	}
}
