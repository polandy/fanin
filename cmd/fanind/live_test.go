package main

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// screenRuntime is a worker runtime whose screen read answers the handle it got.
type screenRuntime struct{ runtime.WorkerRuntime }

func (screenRuntime) Screen(_ context.Context, h runtime.RunHandle) (string, error) {
	return h.Project + " " + h.Host + " " + h.Pane, nil
}

// TestAC20LiveScreensReadTheRunsPane hands the live view's read to the runtime with the run's stored worker.
func TestAC20LiveScreensReadTheRunsPane(t *testing.T) {
	ctx := context.Background()
	run := model.Run{ID: "r1", TaskID: "t1", Worker: model.Worker{Host: hostNUC, Pane: "w1:p2"}}
	got, err := liveScreens{rt: screenRuntime{}}.Screen(ctx, "alpha", run)
	if err != nil || got != "alpha nuc w1:p2" {
		t.Errorf("Screen = %q, %v; want the read of alpha's run on nuc in w1:p2", got, err)
	}
	if _, err := (liveScreens{rt: struct{ runtime.WorkerRuntime }{}}).Screen(ctx, "alpha", run); !errors.Is(err, runtime.ErrNoScreen) {
		t.Errorf("Screen over a runtime without a screen read = %v, want ErrNoScreen", err)
	}
}
