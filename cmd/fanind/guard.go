package main

import (
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/guard"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
)

// useGuard gives the hooks the guard that runs the verify tier before a push and checks commits and stops (GD-1 to GD-5).
func useGuard(cfg config.Source, reports *report.Service, verifier *verify.Service, st *store.Store, fg *forges, log *slog.Logger,
	d deps) error {
	runner := d.runner
	if runner == nil {
		runner = exec.Runner{Secrets: d.secrets}
	}
	gd := guard.Deps{Config: cfg, Runs: reports, Verify: verifier, Runner: runner, Tree: sched.WorktreeOf(st), OnHost: sched.OnTaskHost, Log: log}
	if fg != nil {
		gd.PRs = fg
	}
	g, err := guard.New(gd)
	if err != nil {
		return err
	}
	reports.UseGuard(g)
	return nil
}
