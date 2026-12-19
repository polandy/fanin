package forge

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// The rate-limit waits: a limit that names no reset waits the default, and no wait passes the maximum.
const (
	RateLimitDefaultWait = time.Minute
	RateLimitMaxWait     = 15 * time.Minute
)

// The budget report: remaining points below BudgetLowThreshold are logged, at most once per BudgetCheckInterval.
const (
	BudgetLowThreshold  = 200
	BudgetCheckInterval = 5 * time.Minute
	// BudgetLowLog is the log message of a resource whose remaining points are low.
	BudgetLowLog = "forge: API budget low"
)

// ErrRateLimited is a primary or secondary rate limit of the forge: the call succeeds after the reset, and the
// owner cannot help. It is no auth failure.
var ErrRateLimited = errors.New("forge: rate limited")

// RateLimitedError is a rate limit with the time it lifts; it wraps ErrRateLimited.
type RateLimitedError struct {
	// Until is when the limit lifts, already bounded by RateLimitMaxWait.
	Until time.Time
	// Detail is the forge's answer, or "waiting for an earlier limit" for a call the backoff held back.
	Detail string
	// Secondary marks a secondary (burst) limit, which the client retries before it surfaces (SCENARIOS GH-96).
	Secondary bool
}

// Error names the reset and the forge's answer.
func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("%v until %s: %s", ErrRateLimited, e.Until.UTC().Format(RateLimitClockFormat), e.Detail)
}

// Unwrap makes errors.Is(err, ErrRateLimited) true.
func (e *RateLimitedError) Unwrap() error { return ErrRateLimited }

// RateLimitClockFormat is how status and events show a reset: "HH:MM UTC".
const RateLimitClockFormat = "15:04 UTC"

// RateLimitUntil returns when the rate limit in err lifts; ok is false for any other error.
func RateLimitUntil(err error) (until time.Time, ok bool) {
	var rl *RateLimitedError
	if errors.As(err, &rl) {
		return rl.Until, true
	}
	return time.Time{}, false
}

// Backoff is the one shared rate-limit wait of a forge account: every call of the account honours it.
type Backoff struct {
	mu    sync.Mutex
	until time.Time
}

// Until returns the reset while it lies after now.
func (b *Backoff) Until(now time.Time) (time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.until, b.until.After(now)
}

// Extend moves the reset out to until; an earlier time changes nothing.
func (b *Backoff) Extend(until time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until.After(b.until) {
		b.until = until
	}
}

// RateLimited is implemented by a forge client that keeps a backoff, so status can show it.
type RateLimited interface {
	// RateLimitedUntil returns the reset of an active backoff.
	RateLimitedUntil() (time.Time, bool)
}
