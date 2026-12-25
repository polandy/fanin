package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
)

// newVerifier runs the verify steps of fanin_verify through d's runner, one heavy step per host (AW-17, AW-19).
func newVerifier(cfg config.Source, reports *report.Service, st *store.Store, log *slog.Logger, d deps) (*verify.Service, error) {
	return verify.New(verify.Deps{Config: cfg, Runs: reports, Runner: runnerOf(d), Hosts: hostRunners(cfg, runnerOf(d)),
		Clock: d.clock, Leases: verify.NewLeases(), Tree: sched.WorktreeOf(st), OnHost: sched.OnTaskHost, Log: log,
		Book: d.book, Temp: verifyTemp(runTempOf(cfg, d)), InFlight: d.drain, Passed: verify.NewPassed(),
		Stop: d.verifyStop})
}

// headRef names the worktree's head.
const headRef = "HEAD"

// testFirstOf is the test-first check of fanin_verify: the review's fact, for the projects the review states the order
// for (GitHub forges) and not for a change of review_skip_paths only (SCENARIOS VF-63, GD-14). The push paths run the
// verifier without it.
func testFirstOf(cfg config.Source) verify.TestFirstFunc {
	return func(ctx context.Context, r runtime.Runner, p config.Project, dir string) (model.Fact, error) {
		pass := model.Fact{Name: model.FactTestFirst, Pass: true, Reason: "the review states no order for this project"}
		if p.Forge == "" {
			return pass, nil
		}
		f, ok := cfg.Current().Forges[p.Forge]
		if !ok {
			return model.Fact{}, fmt.Errorf("verify: forge %q of project %s is not configured; add it to forges.yaml", p.Forge, p.Name)
		}
		if f.Kind != config.ForgeGitHub {
			return pass, nil
		}
		fact, err := review.TestFirst(ctx, r, dir, p.Base, headRef)
		if err != nil || fact.Pass || len(p.ReviewSkipPaths) == 0 {
			return fact, err
		}
		broken, err := review.PushOrder(ctx, r, review.Request{Project: p.Name, Dir: dir, Head: headRef}, p.Base, p.ReviewSkipPaths)
		switch {
		case err != nil:
			return model.Fact{}, err
		case broken == nil:
			return pass, nil
		}
		return fact, nil
	}
}
