package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/verifyinit"
	"github.com/polandy/fanin/internal/verifyview"
)

// loopVerifyEnds cancels the fanin_verify tiers of ended runs (SCENARIOS VF-64).
const loopVerifyEnds = "verify-ends"

// verifyServices starts the verify-maintain loop and returns the verify_init and verify view services (VF-29).
func verifyServices(ctx context.Context, cfg config.Source, st *store.Store, d deps, in *intake.Service, fg *forges,
	log *slog.Logger) (*verifyinit.Service, *verifyview.Service, error) {
	vinit, err := newVerifyInit(cfg, st, d, in)
	if err != nil {
		return nil, nil, err
	}
	if err := startVerifyMaintain(ctx, cfg, st, d, in, fg, log); err != nil {
		return nil, nil, err
	}
	vviews, err := newVerifyViews(cfg, st, d)
	if err != nil {
		return nil, nil, err
	}
	return vinit, vviews, nil
}

// newVerifier runs the verify steps of fanin_verify through d's runner, one heavy step per host (AW-17, AW-19).
func newVerifier(cfg config.Source, reports *report.Service, st *store.Store, log *slog.Logger, d deps) (*verify.Service, error) {
	return verify.New(verify.Deps{Config: cfg, Runs: reports, Runner: runnerOf(d), Hosts: hostRunners(cfg, runnerOf(d)),
		Clock: d.clock, Leases: verify.NewLeases(), Tree: sched.WorktreeOf(st), OnHost: sched.OnTaskHost, Log: log,
		Book: d.book, Temp: verifyTemp(runTempOf(cfg, d)), InFlight: d.drain, Passed: verify.NewPassed(),
		Stop: d.verifyStop, Reservations: st})
}

// newVerifiers returns the verifier of the push paths and the one fanin_verify serves, which also checks the
// test-first order (SCENARIOS VF-63) and is cancelled when its run ends (VF-64, VF-65); both share leases and books.
// The tool verifier's WatchEnds runs the run-end watch.
func newVerifiers(cfg config.Source, reports *report.Service, st *store.Store, log *slog.Logger, d deps) (push,
	tool *verify.Service, err error) {
	push, err = newVerifier(cfg, reports, st, log, d)
	if err != nil {
		return nil, nil, err
	}
	ends := verify.NewEnds(reports.RunEnded, st.Changed, push.Leases(), log)
	return push, push.WithTestFirst(testFirstOf(cfg)).WithEnds(ends), nil
}

// startVerifyEnds runs tool's run-end watch past the stop signal until d.verifyStop closes after the drain, so a run
// that ends during the drain has its verify cancelled too (SCENARIOS VF-64); the channel closes when the watch ended.
func startVerifyEnds(ctx context.Context, d deps, tool *verify.Service) <-chan struct{} {
	return d.loops.Go(context.WithoutCancel(ctx), loopVerifyEnds, tool.WatchEnds)
}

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
		fact, err := review.TestFirst(ctx, r, dir, p.Base, verify.HeadRef)
		if err != nil || fact.Pass || len(p.ReviewSkipPaths) == 0 {
			return fact, err
		}
		req := review.Request{Project: p.Name, Dir: dir, Head: verify.HeadRef}
		only, err := review.SkipPathsOnly(ctx, r, req, p.Base, p.ReviewSkipPaths)
		switch {
		case err != nil:
			return model.Fact{}, err
		case only:
			return pass, nil
		}
		return fact, nil
	}
}
