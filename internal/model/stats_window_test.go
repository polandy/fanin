package model

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	return loc
}

// TestParseSpanSF51: see SCENARIOS SF-51. A window comes from a named range or from from/to (RFC 3339, to defaults
// to now); tz aligns today and the buckets.
func TestParseSpanSF51(t *testing.T) {
	zurich := mustLoc(t, "Europe/Zurich")
	for _, tc := range []struct {
		name     string
		in       SpanParams
		from, to time.Time
		bucket   Bucket
	}{
		{"default", SpanParams{}, ago(7 * Day), queryNow, BucketDay},
		{"90d", SpanParams{Range: "90d"}, ago(90 * Day), queryNow, BucketWeek},
		{"today_in_tz", SpanParams{Range: "today", TZ: "Europe/Zurich"},
			time.Date(2026, 12, 5, 0, 0, 0, 0, zurich), queryNow, BucketHour},
		{"from_to", SpanParams{From: "2026-11-01T00:00:00+01:00", To: "2026-12-01T00:00:00+01:00", TZ: "Europe/Zurich"},
			time.Date(2026, 11, 1, 0, 0, 0, 0, zurich), time.Date(2026, 12, 1, 0, 0, 0, 0, zurich), BucketDay},
		{"from_only_ends_now", SpanParams{From: "2026-12-04T10:30:00Z"}, ago(Day), queryNow, BucketHour},
		{"long_is_months", SpanParams{From: "2025-10-01T00:00:00Z", To: "2026-12-01T00:00:00Z"},
			time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), BucketMonth},
	} {
		t.Run("SF-51_"+tc.name, func(t *testing.T) {
			s, err := ParseSpan(tc.in, queryNow)
			if err != nil {
				t.Fatalf("ParseSpan(%+v): %v", tc.in, err)
			}
			if !s.Window.From.Equal(tc.from) || !s.Window.To.Equal(tc.to) || s.Bucket != tc.bucket {
				t.Errorf("span %v..%v %s; want %v..%v %s", s.Window.From, s.Window.To, s.Bucket, tc.from, tc.to, tc.bucket)
			}
		})
	}
}

// TestParseSpanRefusesSF51: see SCENARIOS SF-51. Each bad window is ErrWindow naming the value and the fix.
func TestParseSpanRefusesSF51(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   SpanParams
		want string
	}{
		{"from_after_to", SpanParams{From: "2026-12-02T00:00:00Z", To: "2026-12-01T00:00:00Z"}, "2026-12-02T00:00:00Z"},
		{"from_equals_to", SpanParams{From: "2026-12-01T00:00:00Z", To: "2026-12-01T00:00:00Z"}, "before to"},
		{"to_after_now", SpanParams{From: "2026-12-01T00:00:00Z", To: "2026-12-06T00:00:00Z"}, "leave to out"},
		{"unparsable", SpanParams{From: "yesterday"}, "\"yesterday\""},
		{"date_only", SpanParams{From: "2026-12-01"}, "RFC 3339"},
		{"to_without_from", SpanParams{To: "2026-12-01T00:00:00Z"}, "from"},
		{"unknown_tz", SpanParams{TZ: "Mars/Olympus"}, "\"Mars/Olympus\""},
		{"range_and_from", SpanParams{Range: "7d", From: "2026-12-01T00:00:00Z"}, "either range or from/to"},
	} {
		t.Run("SF-51_"+tc.name, func(t *testing.T) {
			_, err := ParseSpan(tc.in, queryNow)
			if !errors.Is(err, ErrWindow) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ParseSpan(%+v) = %v; want ErrWindow containing %q", tc.in, err, tc.want)
			}
		})
	}
	if _, err := ParseSpan(SpanParams{Range: "3d"}, queryNow); !errors.Is(err, ErrUnknownRange) {
		t.Errorf("ParseSpan(range 3d) = %v; want ErrUnknownRange", err)
	}
}

// TestBucketForSF52: see SCENARIOS SF-52. Hours up to 2 days, days up to 62, weeks up to 366, months above; a DST
// change inside a calendar range does not move it to the next bucket size.
func TestBucketForSF52(t *testing.T) {
	for _, tc := range []struct {
		span time.Duration
		want Bucket
	}{
		{2 * Day, BucketHour}, {2*Day + time.Hour, BucketHour}, {2*Day + 2*time.Hour, BucketDay},
		{62 * Day, BucketDay}, {62*Day + time.Hour, BucketDay}, {63 * Day, BucketWeek},
		{366 * Day, BucketWeek}, {367 * Day, BucketMonth},
	} {
		if got := BucketFor(tc.span); got != tc.want {
			t.Errorf("SF-52: BucketFor(%v) = %s; want %s", tc.span, got, tc.want)
		}
	}
}

// TestSpanBucketsDSTSF52: see SCENARIOS SF-52. Day buckets start at local midnight across a DST change (a 25-hour
// day), weeks on Monday, months on the first; a row lands in the local day it happened.
func TestSpanBucketsDSTSF52(t *testing.T) {
	zurich := mustLoc(t, "Europe/Zurich")
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, zurich) }
	s := Span{Window: Window{From: day(10, 24), To: day(10, 27)}, Loc: zurich, Bucket: BucketDay}
	got := s.Buckets()
	want := []time.Time{day(10, 24), day(10, 25), day(10, 26)}
	if len(got) != len(want) {
		t.Fatalf("SF-52: buckets %v; want %v", got, want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Errorf("SF-52: bucket %d = %v; want %v", i, got[i], want[i])
		}
	}
	late := day(10, 25).Add(24*time.Hour + 30*time.Minute) // 23:30 local on the 25-hour day
	d := Data{Tasks: []TaskFacts{mergedAt("late", projA, late)}}
	pts := Series(MeasureMerged, d, s)
	if f64(pts[1].Value.Value) != "1" || f64(pts[2].Value.Value) != "0" {
		t.Errorf("SF-52: merged per day %s %s %s; want the 23:30 merge on the 25th", f64(pts[0].Value.Value),
			f64(pts[1].Value.Value), f64(pts[2].Value.Value))
	}
	weeks := Span{Window: Window{From: day(11, 4), To: day(11, 20)}, Loc: zurich, Bucket: BucketWeek}.Buckets()
	if len(weeks) != 3 || !weeks[0].Equal(day(11, 2)) || weeks[0].Weekday() != time.Monday {
		t.Errorf("SF-52: week buckets %v; want three starting Monday 2 Nov", weeks)
	}
	months := Span{Window: Window{From: day(10, 15), To: day(12, 2)}, Loc: zurich, Bucket: BucketMonth}.Buckets()
	if len(months) != 3 || !months[1].Equal(day(11, 1)) {
		t.Errorf("SF-52: month buckets %v; want Oct, Nov, Dec", months)
	}
	if _, err := s.ParseBucket(day(10, 25).Format(time.RFC3339)); err != nil {
		t.Errorf("SF-52: ParseBucket of a local day start: %v", err)
	}
	if _, err := s.ParseBucket(day(10, 25).Add(time.Hour).Format(time.RFC3339)); !errors.Is(err, ErrBucket) {
		t.Errorf("SF-52: ParseBucket mid-day = %v; want ErrBucket", err)
	}
}

// TestProjectSetSF53: see SCENARIOS SF-53. A set of two projects counts what the two single projects count; an
// empty set keeps all.
func TestProjectSetSF53(t *testing.T) {
	d := Data{
		Tasks: []TaskFacts{mergedAt("a", projA, ago(time.Hour)), mergedAt("b", projB, ago(time.Hour)),
			mergedAt("c", "gamma", ago(time.Hour))},
		Tokens: []TokenRow{{Project: projA, Model: modelO, At: ago(time.Hour), Billable: 10},
			{Project: projB, Model: modelO, At: ago(time.Hour), Billable: 5},
			{Project: "gamma", Model: modelO, At: ago(time.Hour), Billable: 100}},
	}
	w := Range24h.Window(queryNow).Whole()
	for _, m := range []Measure{MeasureMerged, MeasureTokens} {
		set := Compute(m, d.ForProjects([]string{projA, projB}), w)
		a, b := Compute(m, d.ForProjects([]string{projA}), w), Compute(m, d.ForProjects([]string{projB}), w)
		if *set.Value != *a.Value+*b.Value {
			t.Errorf("SF-53: %s of the set = %v; want %v + %v", m, *set.Value, *a.Value, *b.Value)
		}
		if all := Compute(m, d.ForProjects(nil), w); *all.Value != *Compute(m, d, w).Value {
			t.Errorf("SF-53: %s of the empty set = %v; want all", m, *all.Value)
		}
	}
}
