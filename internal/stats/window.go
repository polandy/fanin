package stats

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
)

// Range is a rolling window that ends now (SCENARIOS SF-18).
type Range string

// The ranges; today starts at midnight UTC.
const (
	RangeToday Range = "today"
	Range1h    Range = "1h"
	Range12h   Range = "12h"
	Range24h   Range = "24h"
	Range2d    Range = "2d"
	Range7d    Range = "7d"
	Range30d   Range = "30d"
)

// DefaultRange is the range of a query that names none.
const DefaultRange = Range7d

// Ranges lists every range in the order the API documents them.
var Ranges = []Range{RangeToday, Range1h, Range12h, Range24h, Range2d, Range7d, Range30d}

var rangeSpan = map[Range]time.Duration{
	Range1h: time.Hour, Range12h: 12 * time.Hour, Range24h: 24 * time.Hour, Range2d: 2 * Day, Range7d: 7 * Day,
	Range30d: 30 * Day,
}

// hourBucketsUpTo is the longest range whose series uses hour buckets; longer ones use days.
const hourBucketsUpTo = 2 * Day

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

// Window is the range ending at now.
func (r Range) Window(now time.Time) Window {
	now = now.UTC()
	if r == RangeToday {
		return Window{From: now.Truncate(Day), To: now}
	}
	return Window{From: now.Add(-rangeSpan[r]), To: now}
}

// Unit is the series bucket of the range: hours up to 2d and for today, days above.
func (r Range) Unit() time.Duration {
	if r == RangeToday || rangeSpan[r] <= hourBucketsUpTo {
		return time.Hour
	}
	return Day
}

// Window is the time span (From, To]: a point at From belongs to the window before.
type Window struct {
	From, To time.Time
}

// Contains reports whether t lies in (From, To].
func (w Window) Contains(t time.Time) bool { return t.After(w.From) && !t.After(w.To) }

// Previous is the window of the same length that ends at From.
func (w Window) Previous() Window { return Window{From: w.From.Add(-w.To.Sub(w.From)), To: w.From} }

// Buckets lists the starts of the unit-aligned buckets (UTC) that overlap w, oldest first.
func (w Window) Buckets(unit time.Duration) []time.Time {
	var out []time.Time
	for b := w.From.Truncate(unit); !b.After(w.To); b = b.Add(unit) {
		if b.Add(unit).After(w.From) {
			out = append(out, b)
		}
	}
	return out
}

// Scope is the part of a window a value is computed over: the whole window, or one bucket of it when Unit is set.
type Scope struct {
	Window Window
	Bucket time.Time
	Unit   time.Duration
}

// Whole scopes all of w.
func (w Window) Whole() Scope { return Scope{Window: w} }

// In scopes the bucket of w that starts at start.
func (w Window) In(start time.Time, unit time.Duration) Scope {
	return Scope{Window: w, Bucket: start, Unit: unit}
}

// ParseBucket scopes the bucket of w that starts at s, an RFC 3339 instant; empty scopes all of w.
func (w Window) ParseBucket(s string, unit time.Duration) (Scope, error) {
	if s == "" {
		return w.Whole(), nil
	}
	start, err := time.Parse(time.RFC3339, s)
	if err == nil {
		for _, b := range w.Buckets(unit) {
			if b.Equal(start) {
				return w.In(b, unit), nil
			}
		}
	}
	return Scope{}, fmt.Errorf("%w: %q is not a bucket start of %s to %s; use the RFC 3339 start of one of its %s buckets", ErrBucket, s,
		w.From.Format(time.RFC3339), w.To.Format(time.RFC3339), unitName(unit))
}

// unitName is the series bucket name of a unit: hour or day.
func unitName(unit time.Duration) string {
	if unit >= Day {
		return BucketDay
	}
	return BucketHour
}

// Bucket names of a series.
const (
	BucketHour = "hour"
	BucketDay  = "day"
)

// BucketName is hour or day, the bucket of r's series.
func (r Range) BucketName() string { return unitName(r.Unit()) }

// has reports whether an instant counts in the scope: inside the window and, for a bucket, truncated to it.
func (s Scope) has(t time.Time) bool {
	return s.Window.Contains(t) && (s.Unit == 0 || t.Truncate(s.Unit).Equal(s.Bucket))
}

// Span is the continuous part of time the scope covers.
func (s Scope) Span() (time.Time, time.Time) {
	from, to := s.Window.From, s.Window.To
	if s.Unit != 0 {
		from, to = maxTime(from, s.Bucket), minTime(to, s.Bucket.Add(s.Unit))
	}
	return from, to
}
