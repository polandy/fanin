package gate

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

// NetworkBackoffMax caps the doubling retry of a forge network outage (see SCENARIOS GH-57).
const NetworkBackoffMax = 10 * time.Minute

// RateLimitMargin is added to a forge rate-limit reset before the gate reads again (SCENARIOS GH-94).
const RateLimitMargin = 5 * time.Second

// KnownRateLimitMax bounds the consecutive waits for resets the forge named, from the first one on (SCENARIOS GH-94).
const KnownRateLimitMax = 6 * time.Hour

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
	// NetworkFailures counts the network failures in a row; they use up no wait and no read error (GH-57).
	NetworkFailures int
	// OutageSince is when the current run of network failures began.
	OutageSince time.Time
	// RateLimits counts the guessed forge rate limits in a row; they use up no wait and no read error (GH-94).
	RateLimits int
	// KnownLimitSince is when the first rate limit with a reset the forge named was read since the last good read.
	KnownLimitSince time.Time
	// RateLimitUntil is the reset of the latest rate limit.
	RateLimitUntil time.Time
	// AdvisorySince is when a pending check outside the required ones was first seen.
	AdvisorySince time.Time
	// RequiredSince is when a required check was first seen not started.
	RequiredSince time.Time
	// RerunSince is when a red check that ran before the fix round was first seen awaiting its re-run.
	RerunSince time.Time
	// Settled is set once the settle re-read is armed.
	Settled bool
	// NoCheckPolls counts the Gitea polls without any status.
	NoCheckPolls int
	// Polls counts the other pending Gitea polls.
	Polls int
}

// Step is the outcome of one gate turn: a final Result, a final error, or a timer armed to come back.
type Step struct {
	// Final is set when the gate is done; Result or Err holds the answer. The Result of a waiting step holds only
	// FullChecks and FullMissing, for the gate reading (SCENARIOS GH-120).
	Final  bool
	Result Result
	// Err wraps ErrUnreachable when the reads kept failing, forge.ErrInvalidRequest for a bad target, or forge.ErrAuth
	// or forge.ErrNotFound at once; nobody is nudged then.
	Err error
	// RateLimitedUntil is the reset of the forge rate limit this turn waits out; zero for any other turn.
	RateLimitedUntil time.Time
	// Stopped is the head whose runs fanind stopped while the gate waits for their rerun, else "" (SCENARIOS GH-123).
	Stopped string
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
	t.ReviewParallel = w.limits.ReviewParallel
	t.AdvisoryDone = !st.AdvisorySince.IsZero() && !t.Now.Before(st.AdvisorySince.Add(w.limits.GitHub.AdvisoryWait.Std()))
	res, err := Read(ctx, w.reader, t)
	step := w.next(st, res, err)
	if step.Final && step.Err == nil && step.Result.Cause == CauseNeverStarted {
		if res, err := w.behindBase(ctx, step.Result); err != nil {
			step = w.readFailed(st, err)
		} else {
			step.Result = res
		}
	}
	if step.Err == nil {
		step.Result = step.Result.keepFull(res)
	}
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
	if errors.Is(err, forge.ErrInvalidRequest) || errors.Is(err, forge.ErrAuth) || errors.Is(err, forge.ErrNotFound) {
		return Step{Final: true, Err: err, State: st}
	}
	if err != nil {
		return w.readFailed(st, err)
	}
	st.ReadErrors, st.NetworkFailures, st.OutageSince = 0, 0, time.Time{}
	st.RateLimits, st.KnownLimitSince, st.RateLimitUntil = 0, time.Time{}, time.Time{}
	if w.target.Kind == forge.KindGitea {
		return w.giteaNext(st, res)
	}
	res.RerunGreen = !st.RerunSince.IsZero() && res.Verdict.IsGreen()
	if res.Verdict == Pending && res.Wait == WaitRerun {
		return w.awaitRerun(st, res, w.clock.Now())
	}
	step := w.githubNext(st, res)
	if !step.Final && res.Wait == WaitStopped {
		step.Stopped = res.Head
	}
	return step
}

// readFailed retries a failed read with doubling backoff (see SCENARIOS GH-6); a network failure is an outage.
func (w *Watcher) readFailed(st State, err error) Step {
	if errors.Is(err, forge.ErrNetwork) {
		return w.networkFailed(st, err)
	}
	if until, ok := forge.RateLimitUntil(err); ok {
		return w.rateLimited(st, until, err)
	}
	st.ReadErrors++
	if st.ReadErrors >= MaxReadErrors {
		return Step{Final: true, State: st, Err: fmt.Errorf("%w: %d failed reads with backoff from %s: %w",
			ErrUnreachable, st.ReadErrors, RetryInterval, err)}
	}
	return w.arm(st, TimerRetry, RetryInterval<<(st.ReadErrors-1))
}

// rateLimited waits out a forge rate limit until its reset plus RateLimitMargin; it uses up no wait and no read
// error. A guessed reset ends the gate once the limit persists past gate.rate_limit_resets resets in a row
// (SCENARIOS GH-94); a reset the forge named is not counted and ends it once such limits last KnownRateLimitMax.
func (w *Watcher) rateLimited(st State, until time.Time, err error) Step {
	now := w.clock.Now()
	if !until.After(now) {
		until = now.Add(forge.RateLimitDefaultWait)
	}
	if forge.RateLimitKnown(err) {
		if st.KnownLimitSince.IsZero() {
			st.KnownLimitSince = now
		}
		if lasted := now.Sub(st.KnownLimitSince); lasted >= KnownRateLimitMax {
			return Step{Final: true, State: st, Err: fmt.Errorf("%w: still rate limited after %s of waiting for resets "+
				"the forge named; the limit is %s: %w", ErrUnreachable, lasted, KnownRateLimitMax, err)}
		}
	} else {
		resets := w.limits.RateLimitResets
		if st.RateLimits >= resets {
			return Step{Final: true, State: st, Err: fmt.Errorf("%w: still rate limited after %d consecutive resets; "+
				"gate.rate_limit_resets is %d: %w", ErrUnreachable, st.RateLimits, resets, err)}
		}
		st.RateLimits++
	}
	st.RateLimitUntil = until
	step := w.arm(st, TimerRetry, until.Add(RateLimitMargin).Sub(now))
	step.RateLimitedUntil = until
	return step
}

// networkFailed waits out a forge network outage with backoff capped at NetworkBackoffMax; it uses up no wait and
// no read error, and ends the gate only once the outage lasts gate.network_outage (see SCENARIOS GH-57).
func (w *Watcher) networkFailed(st State, err error) Step {
	now := w.clock.Now()
	if st.NetworkFailures == 0 {
		st.OutageSince = now
	}
	st.NetworkFailures++
	ends := st.OutageSince.Add(w.limits.NetworkOutage.Std())
	if !now.Before(ends) {
		return Step{Final: true, State: st, Err: fmt.Errorf("%w: forge unreachable for %s (%d network failures); "+
			"gate.network_outage is %s: %w", ErrUnreachable, now.Sub(st.OutageSince), st.NetworkFailures,
			w.limits.NetworkOutage.Std(), err)}
	}
	backoff := RetryInterval
	for i := 1; i < st.NetworkFailures && backoff < NetworkBackoffMax; i++ {
		backoff *= 2
	}
	return w.arm(st, TimerRetry, min(backoff, NetworkBackoffMax, ends.Sub(now)))
}

// Waiting reports whether the episode has seen pending checks and waits on them.
func (st State) Waiting() bool {
	return st.Waits > 0 || !st.RerunSince.IsZero() || st.Polls > 0 || st.NoCheckPolls > 0 || !st.AdvisorySince.IsZero()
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
		if !res.Runs.Active && !now.Before(st.RequiredSince.Add(lim.RequiredWait.Std())) {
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

// awaitRerun holds a red CI result that predates the fix round for required_wait, reading every WatchInterval; a
// run that did not start by then leaves the red as it was (SCENARIOS GH-91).
func (w *Watcher) awaitRerun(st State, res Result, now time.Time) Step {
	if st.RerunSince.IsZero() {
		st.RerunSince = now
	}
	left := st.RerunSince.Add(w.limits.GitHub.RequiredWait.Std()).Sub(now)
	if left <= 0 {
		return Step{Final: true, State: st, Result: *res.Rerun}
	}
	return w.arm(st, TimerWait, min(WatchInterval, left))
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

// neverStarted is the RED of a head on which a required check did not start within required_wait (GH-27, GH-59).
func neverStarted(res Result) Result {
	noun := "check"
	if len(res.Unposted) > 1 {
		noun = "checks"
	}
	out := red(CauseNeverStarted, fmt.Sprintf("required %s %s never started on %s", noun,
		strings.Join(res.Unposted, ", "), res.Head))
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

// pendingNames lists the pending checks that are jobs, in forge order.
func pendingNames(checks []forge.Check) []string {
	var names []string
	for _, c := range checks {
		if c.State == forge.CheckPending && !c.Expected {
			names = append(names, c.Name)
		}
	}
	return names
}

// advisory names the pending checks that branch protection does not need: with required checks configured, every
// pending job outside them. Without any, every check counts as required (fail closed).
func advisory(checks []forge.Check, required []string) []string {
	if len(required) == 0 {
		return nil
	}
	var names []string
	for _, c := range checks {
		if c.State == forge.CheckPending && !c.Expected && !slices.Contains(required, c.Name) {
			names = append(names, c.Name)
		}
	}
	return names
}
