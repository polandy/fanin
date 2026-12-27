package main

import (
	"log/slog"

	"github.com/polandy/fanin/internal/ask"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/decide"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/primages"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/reserve"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// workerSvcs are the services behind the worker tools fanin_ask, fanin_decide, fanin_reserve, fanin_pr_images and fanin_push.
type workerSvcs struct {
	ask      *ask.Service
	decide   *decide.Service
	reserve  *reserve.Service
	prImages *primages.Service
	push     *sched.Pusher
}

// workerServices builds the services behind the worker tools.
func workerServices(live config.Source, reports *report.Service, svc *owner.Service, st *store.Store, fg *forges,
	trees runtime.Runner, verifier pushVerifier, decisions sched.DecisionReader, log *slog.Logger) (workerSvcs, error) {
	var (
		w   workerSvcs
		err error
	)
	if w.ask, err = ask.New(ask.Deps{Runs: reports, Questions: svc, Config: live, Log: log}); err != nil {
		return workerSvcs{}, err
	}
	if w.decide, err = decide.New(decide.Deps{Runs: reports, Store: st, Log: log}); err != nil {
		return workerSvcs{}, err
	}
	if w.reserve, err = reserve.New(reserve.Deps{Runs: reports, Store: st, Config: live, Base: freshBase{f: fg}, Log: log}); err != nil {
		return workerSvcs{}, err
	}
	if w.prImages, err = primages.New(primages.Deps{Runs: reports, Config: live, Forge: fg, Log: log}); err != nil {
		return workerSvcs{}, err
	}
	guarded := trees
	if fg != nil {
		guarded = fg.treeRunner()
	}
	if w.push, err = sched.NewPusher(sched.PusherDeps{Runs: reports, Config: live, Deliverer: pushDeliverer(live, st, fg),
		Worktree: sched.WorktreeOf(st), Heads: sched.GitBranchWork{Runner: trees}, HostHeads: pushHeads(live, trees), Store: st, Log: log,
		Decisions: decisions,
		Guard:     pushGuard{live: live, runner: guarded, verify: verifier}}); err != nil {
		return workerSvcs{}, err
	}
	return w, nil
}
