package model

import (
	"fmt"
	"time"
)

// Bucket is the width of a series bucket (SCENARIOS SF-52).
type Bucket string

// The buckets of a series.
const (
	BucketHour  Bucket = "hour"
	BucketDay   Bucket = "day"
	BucketWeek  Bucket = "week"
	BucketMonth Bucket = "month"
)

// The longest window of each bucket; a DST change may add dstSlack to a calendar range.
const (
	hourBucketsUpTo = 2 * Day
	dayBucketsUpTo  = 62 * Day
	weekBucketsUpTo = 366 * Day
	dstSlack        = time.Hour
	daysPerWeek     = 7
)

// BucketFor is the bucket of a window of length span: hours up to 2 days, days up to 62, weeks up to 366, months above.
func BucketFor(span time.Duration) Bucket {
	switch {
	case span <= hourBucketsUpTo+dstSlack:
		return BucketHour
	case span <= dayBucketsUpTo+dstSlack:
		return BucketDay
	case span <= weekBucketsUpTo+dstSlack:
		return BucketWeek
	}
	return BucketMonth
}

// start is the start of the bucket that holds t in loc.
func (b Bucket) start(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	y, m, d := lt.Date()
	switch b {
	case BucketHour:
		return t.Add(-time.Duration(lt.Minute())*time.Minute - time.Duration(lt.Second())*time.Second -
			time.Duration(lt.Nanosecond()))
	case BucketWeek:
		back := (int(lt.Weekday()) + daysPerWeek - int(time.Monday)) % daysPerWeek
		return time.Date(y, m, d-back, 0, 0, 0, 0, loc)
	case BucketMonth:
		return time.Date(y, m, 1, 0, 0, 0, 0, loc)
	}
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// next is the start of the bucket after the one that starts at start.
func (b Bucket) next(start time.Time, loc *time.Location) time.Time {
	lt := start.In(loc)
	y, m, d := lt.Date()
	switch b {
	case BucketHour:
		return start.Add(time.Hour)
	case BucketWeek:
		return time.Date(y, m, d+daysPerWeek, 0, 0, 0, 0, loc)
	case BucketMonth:
		return time.Date(y, m+1, 1, 0, 0, 0, 0, loc)
	}
	return time.Date(y, m, d+1, 0, 0, 0, 0, loc)
}

// Span is a parsed stats window: the named range it came from (empty for from/to), the window, the time zone that
// aligns days and the series bucket.
type Span struct {
	Range  Range
	Window Window
	Loc    *time.Location
	Bucket Bucket
}

// SpanParams are the raw window parameters of a stats query.
type SpanParams struct {
	Range, From, To, TZ string
}

// ParseSpan reads a window from a named range or from from/to (RFC 3339; to defaults to now), aligned to tz (an IANA
// name, default UTC) (SCENARIOS SF-51). Every bad value is ErrWindow, or ErrUnknownRange for a range.
func ParseSpan(p SpanParams, now time.Time) (Span, error) {
	loc := time.UTC
	if p.TZ != "" {
		l, err := time.LoadLocation(p.TZ)
		if err != nil {
			return Span{}, fmt.Errorf("%w: tz %q is no IANA time zone; use a name such as Europe/Zurich or leave tz out "+
				"for UTC", ErrWindow, p.TZ)
		}
		loc = l
	}
	if p.From == "" && p.To == "" {
		r, err := ParseRange(p.Range)
		if err != nil {
			return Span{}, err
		}
		return r.Span(now, loc), nil
	}
	if p.Range != "" {
		return Span{}, fmt.Errorf("%w: range %q came with from/to; send either range or from/to", ErrWindow, p.Range)
	}
	if p.From == "" {
		return Span{}, fmt.Errorf("%w: to %q came without from; add from, the RFC 3339 start of the window", ErrWindow, p.To)
	}
	from, err := parseInstant("from", p.From)
	if err != nil {
		return Span{}, err
	}
	to := now
	if p.To != "" {
		if to, err = parseInstant("to", p.To); err != nil {
			return Span{}, err
		}
		if to.After(now) {
			return Span{}, fmt.Errorf("%w: to %q is after now (%s); leave to out to end the window now", ErrWindow, p.To,
				now.UTC().Format(time.RFC3339))
		}
	}
	if !from.Before(to) {
		return Span{}, fmt.Errorf("%w: from %q is not before to %s; send a from before to", ErrWindow, p.From,
			to.UTC().Format(time.RFC3339))
	}
	return Span{Window: Window{From: from, To: to}, Loc: loc, Bucket: BucketFor(to.Sub(from))}, nil
}

func parseInstant(name, s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %s %q is no RFC 3339 time; write it as 2026-12-01T00:00:00+01:00", ErrWindow,
			name, s)
	}
	return t, nil
}

func (s Span) loc() *time.Location {
	if s.Loc == nil {
		return time.UTC
	}
	return s.Loc
}

// Whole scopes the span's whole window.
func (s Span) Whole() Scope { return s.Window.Whole() }

// Buckets lists the starts of the buckets that overlap the window, oldest first; the first may start before From.
// A window that ends on a bucket start has no bucket for that instant: the last bucket holds it.
func (s Span) Buckets() []time.Time {
	var out []time.Time
	loc := s.loc()
	for b := s.Bucket.start(s.Window.From, loc); b.Before(s.Window.To); b = s.Bucket.next(b, loc) {
		if s.Bucket.next(b, loc).After(s.Window.From) {
			out = append(out, b)
		}
	}
	return out
}

// In scopes the bucket of the span that starts at start.
func (s Span) In(start time.Time) Scope {
	return Scope{Window: s.Window, Bucket: start, End: s.Bucket.next(start, s.loc())}
}

// ParseBucket scopes the bucket that starts at str, an RFC 3339 instant; empty scopes the whole window.
func (s Span) ParseBucket(str string) (Scope, error) {
	if str == "" {
		return s.Whole(), nil
	}
	start, err := time.Parse(time.RFC3339, str)
	if err == nil {
		for _, b := range s.Buckets() {
			if b.Equal(start) {
				return s.In(b), nil
			}
		}
	}
	return Scope{}, fmt.Errorf("%w: %q is not a bucket start of %s to %s; use the RFC 3339 start of one of its %s buckets",
		ErrBucket, str, s.Window.From.Format(time.RFC3339), s.Window.To.Format(time.RFC3339), s.Bucket)
}
