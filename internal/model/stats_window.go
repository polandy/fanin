package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Errors of a stats query; the API answers each with 400.
var (
	ErrUnknownRange     = errors.New("stats: unknown range")
	ErrUnknownMeasure   = errors.New("stats: unknown metric")
	ErrUnknownDimension = errors.New("stats: unsupported breakdown")
	ErrNoDrill          = errors.New("stats: metric has no task drill-down")
	ErrBucket           = errors.New("stats: bucket outside the range")
	// ErrWindow is a from, to or tz parameter that gives no window.
	ErrWindow = errors.New("stats: bad window")
)

// Range is a rolling window that ends now (SCENARIOS SF-18).
type Range string

// The ranges; today starts at midnight in the query's time zone.
const (
	RangeToday Range = "today"
	Range1h    Range = "1h"
	Range12h   Range = "12h"
	Range24h   Range = "24h"
	Range2d    Range = "2d"
	Range7d    Range = "7d"
	Range30d   Range = "30d"
	Range90d   Range = "90d"
)

// DefaultRange is the range of a query that names none.
const DefaultRange = Range7d

// Ranges lists every range in the order the API documents them.
var Ranges = []Range{RangeToday, Range1h, Range12h, Range24h, Range2d, Range7d, Range30d, Range90d}

var rangeSpan = map[Range]time.Duration{
	Range1h: time.Hour, Range12h: 12 * time.Hour, Range24h: 24 * time.Hour, Range2d: 2 * Day, Range7d: 7 * Day,
	Range30d: 30 * Day, Range90d: 90 * Day,
}

// ParseRange reads a range parameter; empty is DefaultRange.
func ParseRange(s string) (Range, error) {
	if s == "" {
		return DefaultRange, nil
	}
	if r := Range(s); slices.Contains(Ranges, r) {
		return r, nil
	}
	return "", fmt.Errorf("%w %q; use one of %s", ErrUnknownRange, s, joinRanges())
}

func joinRanges() string {
	out := make([]string, len(Ranges))
	for i, r := range Ranges {
		out[i] = string(r)
	}
	return strings.Join(out, ", ")
}

// Window is the range ending at now; today starts at midnight UTC.
func (r Range) Window(now time.Time) Window { return r.windowIn(now, time.UTC) }

func (r Range) windowIn(now time.Time, loc *time.Location) Window {
	if r == RangeToday {
		y, m, d := now.In(loc).Date()
		return Window{From: time.Date(y, m, d, 0, 0, 0, 0, loc), To: now}
	}
	return Window{From: now.Add(-rangeSpan[r]), To: now}
}

// Span is r's window ending at now with its bucket, aligned to loc.
func (r Range) Span(now time.Time, loc *time.Location) Span {
	w := r.windowIn(now, loc)
	return Span{Range: r, Window: w, Loc: loc, Bucket: BucketFor(w.To.Sub(w.From))}
}

// Window is the time span (From, To]: a point at From belongs to the window before.
type Window struct {
	From, To time.Time
}

// Contains reports whether t lies in (From, To].
func (w Window) Contains(t time.Time) bool { return t.After(w.From) && !t.After(w.To) }

// Previous is the window of the same length that ends at From.
func (w Window) Previous() Window { return Window{From: w.From.Add(-w.To.Sub(w.From)), To: w.From} }

// Scope is the part of a window a value is computed over: the whole window, or the bucket [Bucket, End) of it when
// End is set.
type Scope struct {
	Window      Window
	Bucket, End time.Time
}

// Whole scopes all of w.
func (w Window) Whole() Scope { return Scope{Window: w} }

// has reports whether an instant counts in the scope: inside the window and, for a bucket, inside [Bucket, End), or
// at End when the window ends there.
func (s Scope) has(t time.Time) bool {
	return s.Window.Contains(t) && (s.End.IsZero() || !t.Before(s.Bucket) && (t.Before(s.End) || t.Equal(s.End) && s.End.Equal(s.Window.To)))
}

// Span is the continuous part of time the scope covers.
func (s Scope) Span() (time.Time, time.Time) {
	from, to := s.Window.From, s.Window.To
	if !s.End.IsZero() {
		from, to = maxTime(from, s.Bucket), minTime(to, s.End)
	}
	return from, to
}
