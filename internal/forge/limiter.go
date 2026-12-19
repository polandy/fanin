package forge

import (
	"context"
	"time"
)

// The forge call limits fanind applies when fanin.yaml's forge_calls leaves a key unset (SCENARIOS GH-96 to GH-99).
const (
	DefaultMaxConcurrent    = 4
	DefaultMinSpacing       = 250 * time.Millisecond
	DefaultSecondaryRetries = 3
	DefaultPRViewTTL        = 10 * time.Second
)

// The secondary-limit backoff: without retry-after a retry waits SecondaryBaseWait doubled per try plus up to
// 1/SecondaryJitterDiv of it as jitter, never more than SecondaryMaxWait; a longer advised wait is not retried.
const (
	SecondaryBaseWait  = time.Minute
	SecondaryMaxWait   = 2 * time.Minute
	SecondaryJitterDiv = 5
)

// CallCountLog is the log message of the per-operation forge call counts of one budget interval.
const CallCountLog = "forge: API calls"

// Clock is the time source of the Limiter; clock.Clock satisfies it.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Limiter caps the forge calls of the whole process: at most max at once, and starts at least spacing apart.
// A nil Limiter lets every call through.
type Limiter struct {
	clock   Clock
	slots   chan struct{}
	spacing time.Duration
	next    chan time.Time
}

// NewLimiter returns a Limiter of max concurrent calls (at least 1) whose starts lie spacing apart.
func NewLimiter(clk Clock, maxConcurrent int, spacing time.Duration) *Limiter {
	l := &Limiter{clock: clk, slots: make(chan struct{}, max(maxConcurrent, 1)), spacing: spacing,
		next: make(chan time.Time, 1)}
	l.next <- time.Time{}
	return l
}

// Acquire waits for a free slot and the spacing, on the injected clock; the caller runs release when its call ends.
func (l *Limiter) Acquire(ctx context.Context) (release func(), err error) {
	if l == nil {
		return func() {}, nil
	}
	select {
	case l.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	release = func() { <-l.slots }
	var next time.Time
	select {
	case next = <-l.next:
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
	at := next
	if now := l.clock.Now(); now.After(at) {
		at = now
	}
	l.next <- at.Add(l.spacing)
	if wait := at.Sub(l.clock.Now()); wait > 0 {
		select {
		case <-l.clock.After(wait):
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		}
	}
	return release, nil
}
