package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/polandy/fanin/internal/safego"
)

// errLoopPanic marks a stop of fanind by a panic in one of its long-lived loops (SCENARIOS FP-17).
var errLoopPanic = errors.New("fanind: a loop panicked; fanind stops so the service manager restarts it")

// The names of fanind's long-lived loops, as the log and health show them.
const (
	loopScheduler   = "scheduler"
	loopWatchdog    = "watchdog"
	loopResultWatch = "resultwatch"
	loopSelfDeploy  = "selfdeploy"
	loopIntake      = "intake"
	loopNtfyQueue   = "ntfy-queue"
	loopNtfyRelay   = "ntfy-relay"
	loopEventRate   = "eventrate"
	loopDBSize      = "dbsize"
	loopStats       = "stats"
	loopShadow      = "shadow"
	loopHangups     = "hangups"
	loopHostLoad    = "hostload"
	// loopHostCheck runs each project's host_check on its hosts (SCENARIOS LD-16).
	loopHostCheck = "hostcheck"
	// loopPRClose closes the open PRs of tasks that ended without a merge (SCENARIOS PC-4).
	loopPRClose = "prclose"
	// loopVerifyMaintain queues the verify-maintain tasks (SCENARIOS VF-29).
	loopVerifyMaintain = "verify-maintain"
	// loopVerifyHold cuts each verify hold at self_deploy.verify_hold_max (SCENARIOS RP-59).
	loopVerifyHold = "verify-hold"
	// loopRepeat runs the calls a drain refused once after the start or a canceled drain (SCENARIOS RP-60, RP-63).
	loopRepeat = "repeat"
)

// loops starts fanind's long-lived loops. One that panics or ends on an error stops fanind through stop and stays
// named in Problems until the process exits (SCENARIOS FP-17 to FP-19).
type loops struct {
	stop context.CancelCauseFunc
	log  *slog.Logger
	mu   sync.Mutex
	dead []string
}

// newLoops returns the loops that stop fanind through stop.
func newLoops(stop context.CancelCauseFunc, log *slog.Logger) *loops {
	return &loops{stop: stop, log: log}
}

// Go runs fn as the loop name on its own goroutine; the returned channel closes when fn has ended.
func (l *loops) Go(ctx context.Context, name string, fn func(context.Context)) <-chan struct{} {
	return l.GoErr(ctx, name, func(c context.Context) error {
		fn(c)
		return nil
	})
}

// GoErr is Go for a loop that can end on an error; that error stops fanind as it is.
func (l *loops) GoErr(ctx context.Context, name string, fn func(context.Context) error) <-chan struct{} {
	done := make(chan struct{})
	safego.Go(ctx, l.log, func(c context.Context) {
		defer close(done)
		err := safego.Call(c, fn)
		if err == nil {
			return
		}
		l.markDead(name, err)
		var pe *safego.PanicError
		if errors.As(err, &pe) {
			l.log.ErrorContext(c, "fanind: loop panicked; stopping fanind", "loop", name, "panic", pe.Value,
				"stack", string(pe.Stack))
			l.stop(fmt.Errorf("%w: %s: %w", errLoopPanic, name, err))
			return
		}
		l.log.ErrorContext(c, "fanind: loop stopped; stopping fanind", "loop", name, "err", err)
		l.stop(err)
	})
	return done
}

func (l *loops) markDead(name string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dead = append(l.dead, fmt.Sprintf("%s loop is not running: %v", name, err))
}

// Problems names each loop that has died, for health.
func (l *loops) Problems() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.dead...)
}
