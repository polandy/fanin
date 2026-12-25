package main

import (
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
)

// newVerifier runs the verify steps of fanin_verify through d's runner, one heavy step per host (AW-17, AW-19).
func newVerifier(cfg config.Source, reports *report.Service, st *store.Store, log *slog.Logger, d deps) (*verify.Service, error) {
	return verify.New(verify.Deps{Config: cfg, Runs: reports, Runner: runnerOf(d), Hosts: hostRunners(cfg, runnerOf(d)),
		Clock: d.clock, Leases: verify.NewLeases(), Tree: sched.WorktreeOf(st), OnHost: sched.OnTaskHost, Log: log,
		Book: d.book, Temp: verifyTemp(runTempOf(cfg, d)), InFlight: d.drain, Passed: verify.NewPassed(),
		Stop: d.verifyStop, TestFirst: review.TestFirst})
}
