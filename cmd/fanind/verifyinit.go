package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/skills"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verifyinit"
	"github.com/polandy/fanin/internal/verifymaintain"
	"github.com/polandy/fanin/internal/verifyview"
)

// newVerifyInit builds the verify-init service on d's runner (VF-21).
func newVerifyInit(cfg config.Source, st *store.Store, d deps, in *intake.Service) (*verifyinit.Service, error) {
	v, err := verifyinit.New(verifyinit.Deps{Config: cfg, Store: st, Runner: runnerOf(d), Intake: in})
	if err != nil {
		return nil, fmt.Errorf("fanind: %w", err)
	}
	return v, nil
}

// startVerifyMaintain runs the loop that queues each verify skill's maintain task; fg nil checks no merge (VF-29).
func startVerifyMaintain(ctx context.Context, cfg config.Source, st *store.Store, d deps, in *intake.Service, fg *forges,
	log *slog.Logger) error {
	vd := verifymaintain.Deps{Config: cfg, Store: st, Runner: runnerOf(d), Intake: in, Clock: d.clock, Log: log}
	if fg != nil {
		vd.Files = fg
	}
	v, err := verifymaintain.New(vd)
	if err != nil {
		return fmt.Errorf("fanind: %w", err)
	}
	d.loops.Go(ctx, loopVerifyMaintain, v.Run)
	return nil
}

// newVerifyViews builds the verify read views on the store's read pool and d's runner.
func newVerifyViews(cfg config.Source, st *store.Store, d deps) (*verifyview.Service, error) {
	v, err := verifyview.New(verifyview.Deps{Config: cfg, Runner: runnerOf(d), Reader: st.Reader()})
	if err != nil {
		return nil, fmt.Errorf("fanind: %w", err)
	}
	return v, nil
}

// runnerOf is d's runner, the real one when none is set.
func runnerOf(d deps) runtime.Runner {
	if d.runner == nil {
		return exec.Runner{Secrets: d.secrets}
	}
	return d.runner
}

// skillProvisioner provisions embedded skills into a run's worktree through its runner (VF-24).
type skillProvisioner struct{ runner runtime.Runner }

func (p skillProvisioner) Provision(_ context.Context, worktree string, names ...string) (string, error) {
	return skills.Provision(worktree, names...)
}

// RemoveLegacy clears fanin's old in-worktree skill copies through the runner (VF-58).
func (p skillProvisioner) RemoveLegacy(ctx context.Context, log *slog.Logger, worktree string) error {
	return skills.RemoveLegacy(ctx, p.runner, log, worktree)
}
