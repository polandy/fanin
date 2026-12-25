package metrics

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Loop holds the numbers only the scheduler loop knows. The loop sets them, a scrape reads them; every method
// takes a nil receiver, so a daemon without a loop passes none.
type Loop struct {
	noDriver   atomic.Int64
	avoided    atomic.Int64
	deferred   atomic.Int64
	gateSince  atomic.Int64
	stalled    atomic.Int64
	alarms     atomic.Int64
	phaseBad   atomic.Int64
	quota      atomic.Int64
	quotaWarn  atomic.Int64
	mu         sync.Mutex
	loops      map[string]int64
	retries    map[string]int64
	overBudget map[string]int64
	exceeded   map[model.BudgetPhase]int64
	held       map[model.BudgetHold]int64
}

// MergeRetry counts a merge step started again for reason (SCENARIOS MG-22, RP-27).
func (l *Loop) MergeRetry(reason string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.retries == nil {
		l.retries = map[string]int64{}
	}
	l.retries[reason]++
}

// MergeRetries is the number of merge retries of reason since the process started.
func (l *Loop) MergeRetries(reason string) int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.retries[reason]
}

// TokenOverBudget counts a run that crossed level of its measured token budget (SCENARIOS AW-61).
func (l *Loop) TokenOverBudget(level string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.overBudget == nil {
		l.overBudget = map[string]int64{}
	}
	l.overBudget[level]++
}

// TokenOverBudgets is the number of crossings of level since the process started.
func (l *Loop) TokenOverBudgets(level string) int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.overBudget[level]
}

// BudgetExceeded counts a task that ran over the state budget of phase (SCENARIOS WD-28).
func (l *Loop) BudgetExceeded(phase model.BudgetPhase) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.exceeded == nil {
		l.exceeded = map[model.BudgetPhase]int64{}
	}
	l.exceeded[phase]++
}

// StateBudgetExceeded is the number of tasks that ran over the budget of phase since the process started.
func (l *Loop) StateBudgetExceeded(phase model.BudgetPhase) int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.exceeded[phase]
}

// BudgetHeld counts a budget check that did not count the budget because of why (SCENARIOS WD-34).
func (l *Loop) BudgetHeld(why model.BudgetHold) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == nil {
		l.held = map[model.BudgetHold]int64{}
	}
	l.held[why]++
}

// StateBudgetHeld is the number of budget checks held because of why since the process started.
func (l *Loop) StateBudgetHeld(why model.BudgetHold) int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held[why]
}

// ReconcileLoop counts a repair of reason that kept failing and went to the owner.
func (l *Loop) ReconcileLoop(reason string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.loops == nil {
		l.loops = map[string]int64{}
	}
	l.loops[reason]++
}

// ReconcileLoops is the number of escalations of reason since the process started.
func (l *Loop) ReconcileLoops(reason string) int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.loops[reason]
}

// SetStalled records how many projects the last pass found stalled: ready tasks, no worker, no recent event.
func (l *Loop) SetStalled(n int) {
	if l != nil {
		l.stalled.Store(int64(n))
	}
}

// Stalled is the count SetStalled recorded.
func (l *Loop) Stalled() int {
	if l == nil {
		return 0
	}
	return int(l.stalled.Load())
}

// QuotaLimited counts a model quota backoff the loop opened (SCENARIOS GH-69).
func (l *Loop) QuotaLimited() {
	if l != nil {
		l.quota.Add(1)
	}
}

// QuotaWarned counts a usage window that passed its warn_pct (SCENARIOS QD-8).
func (l *Loop) QuotaWarned() {
	if l != nil {
		l.quotaWarn.Add(1)
	}
}

// QuotaWarnings is the number of usage-window warnings since the process started.
func (l *Loop) QuotaWarnings() int64 {
	if l == nil {
		return 0
	}
	return l.quotaWarn.Load()
}

// QuotaLimits is the number of model quota backoffs since the process started.
func (l *Loop) QuotaLimits() int64 {
	if l == nil {
		return 0
	}
	return l.quota.Load()
}

// StallAlarm counts a stalled project the loop raised.
func (l *Loop) StallAlarm() {
	if l != nil {
		l.alarms.Add(1)
	}
}

// StallAlarms is the number of stall alarms since the process started.
func (l *Loop) StallAlarms() int64 {
	if l == nil {
		return 0
	}
	return l.alarms.Load()
}

// PhaseViolation counts a task phase change the transition table does not list (shadow mode).
func (l *Loop) PhaseViolation() {
	if l != nil {
		l.phaseBad.Add(1)
	}
}

// PhaseViolations is the number of phase changes outside the table since the process started.
func (l *Loop) PhaseViolations() int64 {
	if l == nil {
		return 0
	}
	return l.phaseBad.Load()
}

// SetNoDriver records how many open tasks the last reconciliation pass found without a driver.
func (l *Loop) SetNoDriver(n int) {
	if l != nil {
		l.noDriver.Store(int64(n))
	}
}

// NoDriver is the count SetNoDriver recorded.
func (l *Loop) NoDriver() int {
	if l == nil {
		return 0
	}
	return int(l.noDriver.Load())
}

// ReconcileDeferred counts a reconciliation pass that waited for unread store events.
func (l *Loop) ReconcileDeferred() {
	if l != nil {
		l.deferred.Add(1)
	}
}

// ReconcileDeferrals is the number of deferred passes since the process started.
func (l *Loop) ReconcileDeferrals() int64 {
	if l == nil {
		return 0
	}
	return l.deferred.Load()
}

// NudgeAvoided counts a nudge the loop withheld because the budget was spent.
func (l *Loop) NudgeAvoided() {
	if l != nil {
		l.avoided.Add(1)
	}
}

// NudgesAvoided is the number of withheld nudges since the process started.
func (l *Loop) NudgesAvoided() int64 {
	if l == nil {
		return 0
	}
	return l.avoided.Load()
}

// SetOldestGate records when the oldest open gate episode began; ok false says no episode is open.
func (l *Loop) SetOldestGate(since time.Time, ok bool) {
	if l == nil {
		return
	}
	if !ok {
		l.gateSince.Store(0)
		return
	}
	l.gateSince.Store(since.UnixNano())
}

// OldestGate returns the start of the oldest open gate episode.
func (l *Loop) OldestGate() (time.Time, bool) {
	if l == nil {
		return time.Time{}, false
	}
	n := l.gateSince.Load()
	if n == 0 {
		return time.Time{}, false
	}
	return time.Unix(0, n).UTC(), true
}

// Option adds a source of numbers to a scrape.
type Option func(*options)

type options struct {
	loop       *Loop
	clk        clock.Clock
	facts      FactsSource
	suppressed func() map[model.EventType]int64
	dbSize     func() (store.Size, bool)
	streams    *Streams
	timings    *Timings
	hosts      func() []HostLoad
}

// WithSuppressed adds fanin_events_suppressed_total, read from counts at each scrape (SCENARIOS SQ-22).
func WithSuppressed(counts func() map[model.EventType]int64) Option {
	return func(o *options) { o.suppressed = counts }
}

// WithLoop adds the loop's numbers; clk dates the age of the oldest gate episode.
func WithLoop(l *Loop, clk clock.Clock) Option {
	return func(o *options) { o.loop, o.clk = l, clk }
}

// age is the seconds since the oldest gate episode began, 0 without one.
func (o options) age() int64 {
	since, ok := o.loop.OldestGate()
	if !ok || o.clk == nil {
		return 0
	}
	return max(0, int64(o.clk.Now().Sub(since)/time.Second))
}

// WithDBSize adds the database size gauges; size answers the newest sample, ok false before the first one.
func WithDBSize(size func() (store.Size, bool)) Option { return func(o *options) { o.dbSize = size } }
