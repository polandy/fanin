package main

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/sweep"
)

// faninProjects are the projects with loop: fanin.
func faninProjects(cfg config.Config) []config.Project {
	var out []config.Project
	for _, p := range cfg.Projects {
		if p.Loop == config.LoopFanin {
			out = append(out, p)
		}
	}
	return out
}

// startSweep runs the worktree and log sweep (SW-1 to SW-4); the returned channel closes when it has stopped.
func startSweep(ctx context.Context, cfg config.Config, st *store.Store, wt sched.Worktrees, log *slog.Logger,
	d deps) <-chan struct{} {
	done := make(chan struct{})
	sw := sweep.Sweeper{Store: st, Worktrees: wt, Clock: d.clock, Log: log,
		RunsDir: filepath.Join(filepath.Dir(cfg.Store), RunsDir), Retain: sweep.RetainFor,
		WorktreeOf: sched.WorktreeOf}
	safego.Go(ctx, log, func(c context.Context) {
		defer close(done)
		sw.Run(c, faninProjects(cfg))
	})
	return done
}
