package gate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The timer kinds the gate arms; a fired timer of these kinds re-gates the task.
const (
	// TimerRetry re-reads a gate whose read failed (see SCENARIOS GH-6).
	TimerRetry = "gate_retry"
	// TimerWait is one GitHub wait on pending checks; a webhook may re-gate earlier (see SCENARIOS GH-7).
	TimerWait = "gate_wait"
	// TimerSettle re-reads once after pending checks settled.
	TimerSettle = "gate_settle"
	// TimerPoll is one Gitea poll (see SCENARIOS GT-4).
	TimerPoll = "gate_poll"
)

// The gate retry limits (see SCENARIOS GH-6): the first retry comes after RetryInterval, each later one after twice
// the one before.
const (
	RetryInterval = 60 * time.Second
	MaxReadErrors = 5
)

// WatchInterval is how often a GitHub wait reads pending checks again, like gh pr checks --watch (SCENARIOS GH-7).
const WatchInterval = 30 * time.Second

// Timers arms timer rows; a store.Tx is one.
type Timers interface {
	ArmTimer(ctx context.Context, timer store.Timer) (string, error)
}

// State is what one gate episode has used up so far; a new head starts from the zero State.
type State struct {
	// ReadErrors counts the failed reads in a row.
	ReadErrors int
	// Waits counts the GitHub waits on pending checks.
	Waits int
	// WaitEnds is when the current GitHub wait has used up watch_timeout.
	WaitEnds time.Time
	// WatchFailures counts the network failures while waiting; they use up no wait.
	WatchFailures int
	// AdvisorySince is when a pending check outside the required ones was first seen.
	AdvisorySince time.Time
	// RequiredSince is when a required check was first seen not started.
	RequiredSince time.Time
	// Settled is set once the settle re-read is armed.
	Settled bool
	// NoCheckPolls counts the Gitea polls without any status.
	NoCheckPolls int
	// Polls counts the other pending Gitea polls.
	Polls int
}

// Step is the outcome of one gate turn: a final Result, a final error, or a timer armed to come back.
type Step struct {
	// Final is set when the gate is done; Result or Err holds the answer.
	Final  bool
	Result Result
	// Err wraps ErrUnreachable when the reads kept failing, or forge.ErrInvalidRequest for a bad target; nobody is
	// nudged then.
	Err error
	// Timer is the armed timer when the gate is not final.
	Timer store.Timer
	State State
}

// Watcher runs the gate of one task with the wait limits of its project.
type Watcher struct {
	reader  Reader
	clock   clock.Clock
	limits  config.Gate
	target  Target
	project string
	task    model.TaskID
}

// NewWatcher returns the watcher of task in project; limits come from the project config.
func NewWatcher(r Reader, c clock.Clock, limits config.Gate, project string, task model.TaskID, t Target) *Watcher {
	return &Watcher{reader: r, clock: c, limits: limits, target: t, project: project, task: task}
}

// Turn reads the gate once and, unless it is final, arms the timer that brings it back. A timer that cannot be
// armed is an error, never a verdict.
func (w *Watcher) Turn(ctx context.Context, timers Timers, st State) (Step, error) {
	t := w.target
	t.Now = w.clock.Now()
	t.AdvisoryDone = !st.AdvisorySince.IsZero() && !t.Now.Before(st.AdvisorySince.Add(w.limits.GitHub.AdvisoryWait.Std()))
	res, err := Read(ctx, w.reader, t)
	step := w.next(st, res, err)
	if step.Final {
		return step, nil
	}
	id, err := timers.ArmTimer(ctx, step.Timer)
	if err != nil {
		return Step{}, fmt.Errorf("gate: arm %s timer of task %s: %w", step.Timer.Kind, w.task, err)
	}
	step.Timer.ID = id
	return step, nil
}

// next applies the wait policy to one read.
func (w *Watcher) next(st State, res Result, err error) Step {
	if errors.Is(err, forge.ErrInvalidRequest) {
		return Step{Final: true, Err: err, State: st}
	}
	if err != nil {
		return w.readFailed(st, err)
	}
	st.ReadErrors = 0
	if w.target.Kind == forge.KindGitea {
		return w.giteaNext(st, res)
	}
	return w.githubNext(st, res)
}

// readFailed retries a failed read; a network failure while waiting uses up no wait (see SCENARIOS GH-6, GH-7).
func (w *Watcher) readFailed(st State, err error) Step {
	if st.Waits > 0 && errors.Is(err, forge.ErrNetwork) {
		st.WatchFailures++
		if st.WatchFailures > w.limits.GitHub.MaxWatchFailures {
			return Step{Final: true, State: st, Err: fmt.Errorf("%w: %d network failures while waiting: %w",
				ErrUnreachable, st.WatchFailures, err)}
		}
		return w.arm(st, TimerRetry, RetryInterval)
	}
	st.ReadErrors++
	if st.ReadErrors >= MaxReadErrors {
		return Step{Final: true, State: st, Err: fmt.Errorf("%w: %d failed reads with backoff from %s: %w",
			ErrUnreachable, st.ReadErrors, RetryInterval, err)}
	}
	return w.arm(st, TimerRetry, RetryInterval<<(st.ReadErrors-1))
}

// githubNext waits on pending checks up to MaxWaits times of WatchTimeout each, reading every WatchInterval, then
// settles once (see SCENARIOS GH-7).
func (w *Watcher) githubNext(st State, res Result) Step {
	lim := w.limits.GitHub
	if res.Verdict != Pending {
		if st.Waits > 0 && !st.Settled && lim.Settle > 0 {
			st.Settled = true
			return w.arm(st, TimerSettle, lim.Settle.Std())
		}
		return Step{Final: true, Result: res, State: st}
	}
	st.Settled = false
	now := w.clock.Now()
	if len(res.Advisory) > 0 && st.AdvisorySince.IsZero() {
		st.AdvisorySince = now
	}
	if res.Wait == WaitRequired && len(res.Unposted) > 0 {
		if st.RequiredSince.IsZero() {
			st.RequiredSince = now
		}
		since := st.RequiredSince
		if res.Runs.Active && res.Runs.LastActivity.After(since) {
			since = res.Runs.LastActivity
		}
		if !now.Before(since.Add(lim.RequiredWait.Std())) {
			return Step{Final: true, State: st, Result: neverStarted(res)}
		}
	} else {
		st.RequiredSince = time.Time{}
	}
	if res.Wait == WaitAdvisory {
		left := st.AdvisorySince.Add(lim.AdvisoryWait.Std()).Sub(now)
		return w.arm(st, TimerWait, max(time.Second, min(WatchInterval, left)))
	}
	if st.Waits == 0 || !now.Before(st.WaitEnds) {
		if st.Waits >= lim.MaxWaits {
			return Step{Final: true, State: st, Result: waitedOut(res, st.Waits, "waits")}
		}
		st.Waits++
		st.WaitEnds = now.Add(lim.WatchTimeout.Std())
	}
	return w.arm(st, TimerWait, min(WatchInterval, st.WaitEnds.Sub(now)))
}

// waitedOut is the RED of a PR still pending after n waits or polls: unposted when a required check never started,
// else a timeout (see SCENARIOS GH-7, GH-20).
func waitedOut(res Result, n int, unit string) Result {
	switch len(res.Unposted) {
	case 0:
		return red(CauseTimeout, fmt.Sprintf("still %s after %d %s", res.Wait, n, unit))
	case 1:
		return red(CauseUnposted, fmt.Sprintf("required check %s never posted after %d %s", res.Unposted[0], n, unit))
	}
	return red(CauseUnposted, fmt.Sprintf("required checks %s never posted after %d %s",
		strings.Join(res.Unposted, ", "), n, unit))
}

// neverStarted is the RED hold of a head on which a required check did not start within required_wait (GH-25).
func neverStarted(res Result) Result {
	noun := "check"
	if len(res.Unposted) > 1 {
		noun = "checks"
	}
	out := red(CauseUnposted, fmt.Sprintf("required %s %s never started on %s", noun, strings.Join(res.Unposted, ", "),
		res.Head))
	out.Head = res.Head
	return out
}

// giteaNext polls a pending gate: no status becomes NOCI, running checks become RED (see SCENARIOS GT-4).
func (w *Watcher) giteaNext(st State, res Result) Step {
	lim := w.limits.Gitea
	if res.Verdict != Pending {
		return Step{Final: true, Result: res, State: st}
	}
	if res.Wait == WaitNoChecks {
		if st.NoCheckPolls >= lim.NociAfterPolls {
			return Step{Final: true, State: st, Result: Result{Verdict: NoCI,
				Reasons: []string{fmt.Sprintf("%s after %d polls", res.Wait, st.NoCheckPolls)}}}
		}
		st.NoCheckPolls++
		return w.arm(st, TimerPoll, lim.PollInterval.Std())
	}
	if st.Polls >= lim.MaxPolls {
		return Step{Final: true, State: st, Result: waitedOut(res, st.Polls, "polls")}
	}
	st.Polls++
	return w.arm(st, TimerPoll, lim.PollInterval.Std())
}

func (w *Watcher) arm(st State, kind string, d time.Duration) Step {
	return Step{State: st, Timer: store.Timer{Project: w.project, TaskID: w.task, Kind: kind,
		DueAt: w.clock.Now().Add(d)}}
}
