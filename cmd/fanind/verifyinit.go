package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/skills"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verifyinit"
)

// newVerifyInit builds the verify-init service on d's runner (VF-21).
func newVerifyInit(cfg config.Source, st *store.Store, d deps, in *intake.Service) (*verifyinit.Service, error) {
	v, err := verifyinit.New(verifyinit.Deps{Config: cfg, Store: st, Runner: runnerOf(d), Intake: in})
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

func (p skillProvisioner) Provision(ctx context.Context, worktree string, names ...string) error {
	return skills.Provision(ctx, p.runner, worktree, names...)
}
