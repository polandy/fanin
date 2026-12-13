// Package quota recognises Claude's subscription usage-limit notice and reads when it lifts (SCENARIOS GH-64).
package quota

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The waits of a usage limit: a notice without a reset waits DefaultWait and is probed again; no wait is shorter
// than MinWait or longer than MaxWait.
const (
	DefaultWait = 15 * time.Minute
	MinWait     = time.Minute
	MaxWait     = 5 * time.Hour
	// EpisodeGap is how long after a reset a new limit still belongs to the same backoff: no second notification.
	EpisodeGap = 30 * time.Minute
)

// NoticeLines is how many last non-empty lines of a pane or output are searched for the notice.
const NoticeLines = 12

// ClockFormat is how events and status show a reset: "HH:MM UTC".
const ClockFormat = "15:04 UTC"

// KindClaude names the one quota fanin knows: the Claude subscription of its workers and agents.
const KindClaude = "claude"

// The markers of the notice, matched case-insensitively.
const (
	// MarkerLimitReached ends "5-hour limit reached", "weekly limit reached" and "usage limit reached".
	MarkerLimitReached = "limit reached"
	// MarkerEpochSep separates the legacy "Claude AI usage limit reached|<epoch>" from its reset.
	MarkerEpochSep = "|"
)

// ErrLimited is a claude run that stopped on the subscription's usage limit; it lifts at the reset.
var ErrLimited = errors.New("quota: claude usage limit reached")

// LimitedError is ErrLimited with the notice line it was read from.
type LimitedError struct {
	// Notice is the line that showed the limit.
	Notice string
}

// Error names the notice.
func (e *LimitedError) Error() string { return fmt.Sprintf("%v: %s", ErrLimited, e.Notice) }

// Unwrap makes errors.Is(err, ErrLimited) true.
func (e *LimitedError) Unwrap() error { return ErrLimited }

// NoticeOf returns the notice line of a LimitedError in err.
func NoticeOf(err error) (string, bool) {
	var le *LimitedError
	if errors.As(err, &le) {
		return le.Notice, true
	}
	return "", false
}

var (
	epochRe = regexp.MustCompile(`(?i)limit reached\|(\d{9,11})`)
	resetRe = regexp.MustCompile(`(?i)resets\s+(?:(mon|tue|wed|thu|fri|sat|sun)[a-z]*\s+)?` +
		`(\d{1,2})(?::(\d{2}))?\s*(am|pm)?(?:\s*\(([A-Za-z_]+(?:/[A-Za-z_+-]+)*)\))?`)
)

// Find returns the usage-limit notice among the last NoticeLines non-empty lines of text; a notice higher up is
// history, not the current state.
func Find(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	seen := 0
	for i := len(lines) - 1; i >= 0 && seen < NoticeLines; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		seen++
		if strings.Contains(strings.ToLower(line), MarkerLimitReached) && isLimit(line) {
			return line, true
		}
	}
	return "", false
}

// isLimit tells Claude's usage notice from any other "limit reached" line, such as a tool's own.
func isLimit(line string) bool {
	l := strings.ToLower(line)
	return strings.Contains(l, "usage limit reached") || strings.Contains(l, "hour limit reached") ||
		strings.Contains(l, "weekly limit reached") || strings.Contains(l, "opus limit reached") ||
		strings.Contains(l, "session limit reached")
}

// Until returns when the limit of notice lifts, seen at now: the epoch, else the next named clock time in the
// notice's zone or now's, else now plus DefaultWait; bounded to [now+MinWait, now+MaxWait]. reset says whether the
// notice named one.
func Until(notice string, now time.Time) (until time.Time, reset bool) {
	until, reset = parseReset(notice, now)
	if !reset {
		until = now.Add(DefaultWait)
	}
	if lo := now.Add(MinWait); until.Before(lo) {
		until = lo
	}
	if hi := now.Add(MaxWait); until.After(hi) {
		until = hi
	}
	return until, reset
}

func parseReset(notice string, now time.Time) (time.Time, bool) {
	if m := epochRe.FindStringSubmatch(notice); m != nil {
		sec, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil {
			return time.Unix(sec, 0).In(now.Location()), true
		}
	}
	m := resetRe.FindStringSubmatch(notice)
	if m == nil {
		return time.Time{}, false
	}
	hour, _ := strconv.Atoi(m[2])
	minute := 0
	if m[3] != "" {
		minute, _ = strconv.Atoi(m[3])
	}
	switch strings.ToLower(m[4]) {
	case "am":
		if hour == 12 {
			hour = 0
		}
	case "pm":
		if hour < 12 {
			hour += 12
		}
	}
	if hour > 23 || minute > 59 {
		return time.Time{}, false
	}
	loc := now.Location()
	if m[5] != "" {
		if l, err := time.LoadLocation(m[5]); err == nil {
			loc = l
		}
	}
	local := now.In(loc)
	at := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	for i := 0; i < 8; i++ {
		if at.After(now) && (m[1] == "" || strings.EqualFold(at.Weekday().String()[:3], m[1])) {
			return at, true
		}
		at = at.AddDate(0, 0, 1)
	}
	return time.Time{}, false
}

// Describe is the event and status text of a backoff: "claude quota exhausted until HH:MM UTC".
func Describe(kind string, until time.Time) string {
	return fmt.Sprintf("%s quota exhausted until %s", kind, until.UTC().Format(ClockFormat))
}

// Limit is one quota backoff that lasts.
type Limit struct {
	Kind  string
	Until time.Time
}

// Backoff is the daemon-wide wait of each quota kind; the loop extends it, status reads it. The zero value is ready.
type Backoff struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// Extend moves the reset of kind out to until; an earlier time changes nothing.
func (b *Backoff) Extend(kind string, until time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.until == nil {
		b.until = map[string]time.Time{}
	}
	if until.After(b.until[kind]) {
		b.until[kind] = until
	}
}

// Until returns the reset of kind and whether it lies after now.
func (b *Backoff) Until(kind string, now time.Time) (time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u := b.until[kind]
	return u, u.After(now)
}

// Active lists the backoffs that last at now, by kind.
func (b *Backoff) Active(now time.Time) []Limit {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Limit
	for k, u := range b.until {
		if u.After(now) {
			out = append(out, Limit{Kind: k, Until: u})
		}
	}
	slices.SortFunc(out, func(a, b Limit) int { return strings.Compare(a.Kind, b.Kind) })
	return out
}
