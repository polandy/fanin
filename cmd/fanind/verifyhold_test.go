package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
)

// TestRP59DaemonCutsTheHold covers SCENARIOS RP-59: fanind's drain reads self_deploy.verify_hold_max live when a hold
// begins, and its loop cuts the hold on the clock.
func TestRP59DaemonCutsTheHold(t *testing.T) {
	withLimit := func(d time.Duration) config.Config {
		return config.Config{SelfDeploy: &config.SelfDeploy{VerifyHoldMax: config.Duration(d)}}
	}
	log := slog.New(slog.DiscardHandler)
	clk := clock.NewManual(t0)
	live := config.NewLive(withLimit(90 * time.Second))
	ds := newDrainState(live, log, clk)
	live.Set(withLimit(2 * time.Minute))
	if _, err := ds.BeginVerify("r1"); err != nil {
		t.Fatal(err)
	}
	cut := ds.Cut()
	ds.Start()
	if ds.CutHold(clk.Now().Add(90 * time.Second)) {
		t.Fatal("the hold was cut at the limit read before the reload")
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	d := deps{drain: ds, loops: newLoops(cancel, log)}
	done := startVerifyHold(ctx, d)
	clk.Advance(2 * time.Minute)
	<-cut
	cancel(nil)
	<-done
}
