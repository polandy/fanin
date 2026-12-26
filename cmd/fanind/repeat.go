package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/drain/repeat"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// errNoPane is a repeat's answer for a worker while fanind runs without a scheduler, so without worker panes.
var errNoPane = errors.New("fanind: no worker runtime to reach the pane")

// newRepeats stores the verify and push calls a drain refused and runs them again after the restart; rt tells the
// worker in its pane (SCENARIOS RP-60).
func newRepeats(st *store.Store, v repeat.Verifier, p repeat.Pusher, rt runtime.WorkerRuntime, log *slog.Logger,
	d deps) (*repeat.Repeater, error) {
	return repeat.New(repeat.Deps{Store: st, Verify: v, Push: p, Drain: d.drain, Log: log,
		Tell: func(ctx context.Context, project string, run model.Run, text string) error {
			if rt == nil {
				return fmt.Errorf("%w: run %s", errNoPane, run.ID)
			}
			return rt.Prompt(ctx, runtime.HandleOf(project, run), text)
		}})
}

// startRepeats cuts each verify hold at self_deploy.verify_hold_max and replays the stored calls once (SCENARIOS
// RP-59, RP-60).
func startRepeats(ctx context.Context, r *repeat.Repeater, log *slog.Logger, d deps) {
	d.loops.Go(ctx, loopVerifyHold, d.drain.WatchHold)
	d.loops.Go(ctx, loopRepeat, func(ctx context.Context) {
		if err := r.Replay(ctx); err != nil && ctx.Err() == nil {
			log.ErrorContext(ctx, "fanind: replay of the calls the drain refused failed", "err", err)
		}
	})
}
