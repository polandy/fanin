package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const stepTestName = "test"

// brokenOrderGit answers the history of a branch whose one commit changes source and tests together, not pushed.
type brokenOrderGit struct{}

func (brokenOrderGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	a := strings.Join(cmd.Argv, " ")
	switch {
	case strings.Contains(a, " log "):
		return runtime.Result{Stdout: []byte("\x1eaaaaaaaaaaaaaaaa\n\nMakefile\ntests/t.sh\n")}, nil
	case strings.Contains(a, "--abbrev-ref"):
		return runtime.Result{Stdout: []byte("feat/x\n")}, nil
	case strings.Contains(a, "--quiet"):
		return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 1}
	}
	return runtime.Result{}, nil
}

// TestNewVerifierChecksTheTestFirstOrderVF63 covers SCENARIOS VF-63: the verifier fanind wires has the test-first
// check, so a missing wiring cannot go unnoticed.
func TestNewVerifierChecksTheTestFirstOrderVF63(t *testing.T) {
	const run, token = model.RunID("r1"), "run-token"
	log := slog.New(slog.DiscardHandler)
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	cfg := config.Config{Projects: []config.Project{{Name: project, Path: "/srv/src/alpha", WorktreeDir: thTrees,
		Base: baseBranch, Host: config.HostLocal, Verify: []config.VerifyStep{{Name: stepTestName, Run: "make test"}}}}}
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "x", Prompt: "p", Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: run, TaskID: "t1", Number: 1, State: model.RunWorking, Token: token})
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterResource(t.Context(), model.Resource{Kind: model.ResourceWorktree, Locator: thTree("t1"),
		Project: project, TaskID: "t1"}); err != nil {
		t.Fatal(err)
	}
	d := deps{clock: clk, runner: brokenOrderGit{}, drain: drain.New()}
	v, err := newVerifier(cfg, report.New(st, clk, log), st, log, d)
	if err != nil {
		t.Fatal(err)
	}
	res, err := v.Run(t.Context(), run, token)
	if err != nil || res.Outcome != faninmcp.OutcomeFail || res.Step != verify.StepTestFirst {
		t.Fatalf("Run = %+v, %v; want fail at step test-first", res, err)
	}
}
