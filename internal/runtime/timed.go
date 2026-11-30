package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/safego"
)

type timed struct {
	inner Runner
	clk   clock.Clock
	log   *slog.Logger
}

// Timed wraps inner so every Cmd is bounded by its Timeout on clk; a call without one is refused.
// Expiry cancels the context handed to inner and returns a *TimeoutError.
func Timed(inner Runner, clk clock.Clock, log *slog.Logger) Runner {
	return timed{inner: inner, clk: clk, log: log}
}

// Run validates cmd, runs it under its Timeout and maps expiry to a *TimeoutError.
func (t timed) Run(ctx context.Context, cmd Cmd) (Result, error) {
	if err := cmd.Validate(); err != nil {
		return Result{}, err
	}
	rctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	deadline := t.clk.After(cmd.Timeout)
	te := &TimeoutError{Argv: cmd.Argv, Timeout: cmd.Timeout}
	safego.Go(rctx, t.log, func(ctx context.Context) {
		select {
		case <-deadline:
			cancel(te)
		case <-ctx.Done():
		}
	})
	res, err := t.inner.Run(rctx, cmd)
	if err != nil && errors.Is(context.Cause(rctx), te) {
		return res, fmt.Errorf("run %q: %w", cmd.Argv[0], te)
	}
	return res, err
}
