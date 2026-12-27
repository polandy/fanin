package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// stepFileMark starts the group file name the verify wrapper and its kill take as their fourth argument.
const stepFileMark = "fanin-verify-"

// killableSteps fakes a host: a wrapped step runs until the kill of its group file; every other command passes.
type killableSteps struct {
	mu      sync.Mutex
	started chan struct{}
	killed  map[string]chan struct{}
	kills   chan struct{}
}

func (k *killableSteps) group(file string) chan struct{} {
	k.mu.Lock()
	defer k.mu.Unlock()
	ch, ok := k.killed[file]
	if !ok {
		ch = make(chan struct{})
		k.killed[file] = ch
	}
	return ch
}

func (k *killableSteps) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if len(cmd.Argv) < 6 || !strings.HasPrefix(cmd.Argv[4], stepFileMark) {
		return runtime.Result{}, nil
	}
	ch := k.group(cmd.Argv[4])
	if len(cmd.Argv) == 6 {
		close(ch)
		k.kills <- struct{}{}
		return runtime.Result{}, nil
	}
	k.started <- struct{}{}
	<-ch
	return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 137}
}

// TestVerifyEndsOutlivesTheStopSignal covers SCENARIOS VF-64: the run-end watch fanind starts keeps running after the
// stop signal, so a run that ends during the stop drain has its verify cancelled and the drain is not held by it.
func TestVerifyEndsOutlivesTheStopSignal(t *testing.T) {
	const (
		run   = model.RunID("r1")
		token = "run-token"
	)
	log := slog.New(slog.DiscardHandler)
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	cfg := config.Config{Projects: []config.Project{{Name: project, Path: alphaPath, WorktreeDir: thTrees,
		Base: baseBranch, Host: config.HostLocal,
		Verify: []config.VerifyStep{{Name: stepTestName, Run: "make test-heavy", Heavy: true}}}}}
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
	host := &killableSteps{started: make(chan struct{}, 1), killed: map[string]chan struct{}{}, kills: make(chan struct{}, 1)}
	sigCtx, signal := context.WithCancel(t.Context())
	defer signal()
	d := deps{clock: clk, runner: host, drain: drain.New(), verifyStop: make(chan struct{}),
		loops: newLoops(func(error) {}, log)}
	_, tool, err := newVerifiers(cfg, report.New(st, clk, log), st, log, d)
	if err != nil {
		t.Fatal(err)
	}
	watchDone := startVerifyEnds(sigCtx, d, tool)

	type answer struct {
		res faninmcp.VerifyResult
		err error
	}
	answered := make(chan answer, 1)
	safego.Go(t.Context(), log, func(ctx context.Context) {
		res, err := tool.Run(ctx, run, token)
		answered <- answer{res, err}
	})
	<-host.started
	signal()
	d.drain.Stop()
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, run, model.RunFailed, "test")
	}); err != nil {
		t.Fatal(err)
	}

	<-host.kills
	if got := <-answered; !errors.Is(got.err, verify.ErrRunEnded) {
		t.Errorf("VF-64: Run of a run that ended in the drain = %+v, %v; want %v", got.res, got.err, verify.ErrRunEnded)
	}
	<-d.drain.VerifyIdle()
	close(d.verifyStop)
	<-watchDone
}
