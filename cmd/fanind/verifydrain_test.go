package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// TestNewVerifierAsksTheDrain covers SCENARIOS RP-53: the verifier fanind wires counts its runs in the daemon's drain,
// so a drain refuses a new one.
func TestNewVerifierAsksTheDrain(t *testing.T) {
	const (
		run   = model.RunID("r1")
		token = "run-token"
	)
	log := slog.New(slog.DiscardHandler)
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	cfg := config.Config{Projects: []config.Project{{Name: project, Path: "/srv/src/alpha", WorktreeDir: "/srv/trees",
		Base: baseBranch, Host: config.HostLocal, Verify: []config.VerifyStep{{Name: "test", Run: "make test"}}}}}
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "x", Prompt: "p", Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: run, TaskID: "t1", Number: 1, State: model.RunWorking, Token: token})
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterResource(t.Context(), model.Resource{Kind: model.ResourceWorktree, Locator: "/srv/trees/t1-x",
		Project: project, TaskID: "t1"}); err != nil {
		t.Fatal(err)
	}
	steps := &recordedGit{}
	d := deps{clock: clk, runner: steps, drain: drain.New()}
	v, err := newVerifier(cfg, report.New(st, clk, log), st, log, d)
	if err != nil {
		t.Fatal(err)
	}

	if res, err := v.Run(t.Context(), run, token); err != nil || res.Outcome != faninmcp.OutcomePass {
		t.Fatalf("Run before the drain = %+v, %v; want a pass", res, err)
	}
	ran := len(steps.argv)
	if ran == 0 {
		t.Fatal("the verify run before the drain called nothing")
	}
	d.drain.Start()
	if _, err := v.Run(t.Context(), run, token); !errors.Is(err, drain.ErrDraining) {
		t.Errorf("Run in the drain = %v, want %v", err, drain.ErrDraining)
	}
	if len(steps.argv) != ran {
		t.Errorf("the refused verify run called %q", steps.argv[ran:])
	}
}
