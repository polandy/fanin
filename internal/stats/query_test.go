package stats

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// queryNow is not on an hour, so rolling windows start mid-bucket.
var queryNow = time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)

const (
	projA  = "alpha"
	projB  = "beta"
	hostA  = "nuc"
	hostB  = "pi"
	modelO = "claude-opus-5-5"
	modelS = "claude-sonnet-5-5"
)

func ago(d time.Duration) time.Time { return queryNow.Add(-d) }

func mergedAt(id, project string, at time.Time) TaskFacts {
	return TaskFacts{TaskID: model.TaskID(id), Project: project, Outcome: OutcomeMerged, FinishedAt: at, Runs: 1}
}

// queryData: two merges of alpha, a cancel of beta, ledger rows, CI runs and slot hours within the last 2 hours.
func queryData() Data {
	return Data{
		Tasks: []TaskFacts{
			{TaskID: "a1", Project: projA, Outcome: OutcomeMerged, CreatedAt: ago(3 * time.Hour),
				FirstStartedAt: ago(2 * time.Hour), FinishedAt: ago(time.Hour), Runs: 1, ZeroTouch: true,
				FirstReview: model.ReviewReady, BillableTokens: 1000, USDEq: usd(1)},
			{TaskID: "a2", Project: projA, Outcome: OutcomeMerged, CreatedAt: ago(6 * time.Hour),
				FirstStartedAt: ago(5 * time.Hour), FinishedAt: ago(2 * time.Hour), Runs: 2,
				FirstReview: model.ReviewNotReady, BillableTokens: 3000, RealQuestions: 2},
			{TaskID: "a3", Project: projA, Outcome: OutcomeMerged, FinishedAt: ago(90 * time.Minute), Runs: 1,
				BillableTokens: 2000, USDEq: usd(2)},
			{TaskID: "b1", Project: projB, Outcome: OutcomeCanceled, FinishedAt: ago(30 * time.Minute),
				FirstReview: model.ReviewNotReady, RealQuestions: 1},
		},
		Tokens: []TokenRow{
			{TaskID: "a1", Project: projA, Model: modelO, At: ago(time.Hour), Billable: 1000, USD: usd(1)},
			{TaskID: "a2", Project: projA, Model: modelS, At: ago(2 * time.Hour), Billable: 3000},
			{TaskID: "b1", Project: projB, Model: modelO, At: ago(20 * time.Minute), Billable: 500, USD: usd(0.5)},
			{Project: projB, Model: modelO, At: ago(10 * time.Minute), Billable: 100, USD: usd(0.1)},
		},
		CI: []CIRow{
			{TaskID: "a1", Project: projA, At: ago(70 * time.Minute)},
			{TaskID: "a2", Project: projA, At: ago(150 * time.Minute), Red: true},
			{TaskID: "a2", Project: projA, At: ago(130 * time.Minute)},
			{TaskID: "b1", Project: projB, At: ago(40 * time.Minute), Red: true},
		},
		Slots: []SlotHour{
			{Hour: time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), Host: hostA, Busy: 3600, Available: 7200},
			{Hour: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC), Host: hostA, Busy: 1800, Available: 3600},
			{Hour: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC), Host: hostB, Busy: 0, Available: 1800},
		},
	}
}

// noValue and twoThirds are how f64 prints nil and 2/3.
const (
	noValue   = "nil"
	twoThirds = "0.6666666666666666"
)

func f64(v *float64) string {
	if v == nil {
		return noValue
	}
	return strconv.FormatFloat(*v, 'g', -1, 64)
}

// TestParseRangeSF18: see SCENARIOS SF-18. Every range is a rolling window ending now with its bucket unit; an
// unknown value is an error that lists the valid ones.
func TestParseRangeSF18(t *testing.T) {
	for _, tc := range []struct {
		in   string
		from time.Time
		unit time.Duration
	}{
		{"today", time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), time.Hour},
		{"1h", ago(time.Hour), time.Hour},
		{"12h", ago(12 * time.Hour), time.Hour},
		{"24h", ago(24 * time.Hour), time.Hour},
		{"2d", ago(48 * time.Hour), time.Hour},
		{"7d", ago(7 * Day), Day},
		{"30d", ago(30 * Day), Day},
		{"", ago(7 * Day), Day},
	} {
		t.Run("SF-18_range_"+tc.in, func(t *testing.T) {
			r, err := ParseRange(tc.in)
			if err != nil {
				t.Fatalf("ParseRange(%q): %v", tc.in, err)
			}
			w := r.Window(queryNow)
			if !w.From.Equal(tc.from) || !w.To.Equal(queryNow) || r.Unit() != tc.unit {
				t.Errorf("%q: window %v..%v unit %v; want %v..%v unit %v", tc.in, w.From, w.To, r.Unit(), tc.from,
					queryNow, tc.unit)
			}
		})
	}
	for _, bad := range []string{"3d", "1H", "week", "90d"} {
		t.Run("SF-18_unknown_"+bad, func(t *testing.T) {
			_, err := ParseRange(bad)
			if !errors.Is(err, ErrUnknownRange) || !strings.Contains(err.Error(), "today, 1h, 12h, 24h, 2d, 7d, 30d") {
				t.Errorf("ParseRange(%q) = %v; want ErrUnknownRange listing the ranges", bad, err)
			}
		})
	}
}

// TestWindowEdgesSF18: see SCENARIOS SF-18. A merge exactly at the start of a range counts in the previous window,
// one exactly at now in the current window, in the last series bucket and in the breakdown by project; never both.
func TestWindowEdgesSF18(t *testing.T) {
	for _, r := range Ranges {
		t.Run("SF-18_edges_"+string(r), func(t *testing.T) {
			w := r.Window(queryNow)
			d := Data{Tasks: []TaskFacts{mergedAt("start", projA, w.From), mergedAt("now", projB, w.To)}}
			cur, prev := Compute(MeasureMerged, d, w.Whole()), Compute(MeasureMerged, d, w.Previous().Whole())
			if f64(cur.Value) != "1" || f64(prev.Value) != "1" {
				t.Fatalf("merged = %s now, %s before; want 1 and 1", f64(cur.Value), f64(prev.Value))
			}
			drill, err := Drill(MeasureMerged, d, w.Whole())
			if err != nil || len(drill) != 1 || drill[0].TaskID != "now" {
				t.Errorf("Drill = %+v, %v; want only the merge at now", drill, err)
			}
			pts := Series(MeasureMerged, d, w, r.Unit())
			last := pts[len(pts)-1]
			var total float64
			for _, p := range pts {
				total += *p.Value.Value
			}
			if total != 1 || f64(last.Value.Value) != "1" || !last.Start.Equal(queryNow.Truncate(r.Unit())) {
				t.Errorf("series total %v, last %v at %v; want 1 in the bucket of now", total, f64(last.Value.Value), last.Start)
			}
			groups := Breakdown(MeasureMerged, DimProject, d, w.Whole())
			if len(groups) != 1 || groups[0].Key != projB || f64(groups[0].Value.Value) != "1" {
				t.Errorf("Breakdown = %+v; want beta 1 only", groups)
			}
		})
	}
}

// TestComputeSF19: see SCENARIOS SF-19. Each measure over the fixture of the last 3 hours.
func TestComputeSF19(t *testing.T) {
	w := Window{From: ago(3 * time.Hour), To: queryNow}
	for _, tc := range []struct {
		m                  Measure
		value, cover, usdv string
		samples            int
	}{
		{MeasureMerged, "3", "1", noValue, 3},
		{MeasureCycleP50, "3600", twoThirds, noValue, 2},
		{MeasureCycleP85, "10800", twoThirds, noValue, 2},
		{MeasureLeadP50, "7200", twoThirds, noValue, 2},
		{MeasureFirstReview, "0.3333333333333333", "1", noValue, 3},
		{MeasureZeroTouch, "0.3333333333333333", "1", noValue, 3},
		{MeasureRunsPerMerge, "1.3333333333333333", "1", noValue, 3},
		{MeasureTokensPerMerge, "2000", "1", noValue, 3},
		{MeasureTokens, "4600", "1", noValue, 4},
		{MeasureRealQuestions, "3", "1", noValue, 2},
		{MeasureCIRed, "0.5", "1", noValue, 4},
		{MeasureSlotUtilisation, "0.45454545454545453", "1", noValue, 3},
	} {
		t.Run("SF-19_"+string(tc.m), func(t *testing.T) {
			v := Compute(tc.m, queryData(), w.Whole())
			got := []any{f64(v.Value), v.Samples, f64(v.Coverage), f64(v.USD)}
			if d := cmp.Diff([]any{tc.value, tc.samples, tc.cover, tc.usdv}, got); d != "" {
				t.Errorf("Compute(%s) value, samples, coverage, usd (-want +got):\n%s", tc.m, d)
			}
		})
	}
	t.Run("SF-19_usd_when_every_row_is_priced", func(t *testing.T) {
		recent := Window{From: ago(70 * time.Minute), To: queryNow}.Whole()
		if v := Compute(MeasureTokens, queryData(), recent); f64(v.USD) != "1.6" {
			t.Errorf("tokens usd = %s, want 1.6", f64(v.USD))
		}
		if v := Compute(MeasureTokensPerMerge, queryData(), recent); f64(v.USD) != "1" {
			t.Errorf("tokens_per_merge usd = %s, want 1", f64(v.USD))
		}
	})
	t.Run("SF-19_an_empty_range_has_no_ratio_and_zero_counts", func(t *testing.T) {
		for _, m := range Measures {
			v := Compute(m, Data{}, w.Whole())
			want := noValue
			if m == MeasureMerged || m == MeasureTokens || m == MeasureRealQuestions {
				want = "0"
			}
			if f64(v.Value) != want || v.Samples != 0 || v.Coverage != nil {
				t.Errorf("%s on no data = %s, %d samples, coverage %s; want %s, 0, nil", m, f64(v.Value), v.Samples,
					f64(v.Coverage), want)
			}
		}
	})
	t.Run("SF-19_unknown_metric", func(t *testing.T) {
		if _, err := ParseMeasure("velocity"); !errors.Is(err, ErrUnknownMeasure) || !strings.Contains(err.Error(), "merged") {
			t.Errorf("ParseMeasure = %v; want ErrUnknownMeasure listing the metrics", err)
		}
	})
	t.Run("SF-19_slot_hours_weigh_by_overlap", func(t *testing.T) {
		v := Compute(MeasureSlotUtilisation, queryData(), Window{From: ago(time.Hour), To: queryNow}.Whole())
		// Busy 1800+900+0 of available 3600+1800+900 seconds: half of each 10:00 row lies in the window.
		if f64(v.Value) != "0.42857142857142855" || v.Samples != 3 {
			t.Errorf("utilisation = %s over %d hours, want 3/7 over 3", f64(v.Value), v.Samples)
		}
	})
}

// TestSeriesSF20: see SCENARIOS SF-20. Buckets are unit-aligned in UTC, the first one partial, and their counts add
// up to the window's.
func TestSeriesSF20(t *testing.T) {
	d := queryData()
	w := Range24h.Window(queryNow)
	pts := Series(MeasureMerged, d, w, Range24h.Unit())
	if len(pts) != 25 || !pts[0].Start.Equal(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("24h series has %d buckets from %v; want 25 from 2026-12-04T10:00Z", len(pts), pts[0].Start)
	}
	got := map[string]string{}
	var total float64
	for _, p := range pts {
		total += *p.Value.Value
		if *p.Value.Value > 0 {
			got[p.Start.Format("15:04")] = f64(p.Value.Value)
		}
	}
	if d := cmp.Diff(map[string]string{"08:00": "1", "09:00": "2"}, got); d != "" || total != 3 {
		t.Errorf("merges by bucket (-want +got):\n%s total %v", d, total)
	}
	days := Series(MeasureMerged, d, Range7d.Window(queryNow), Range7d.Unit())
	if len(days) != 8 || !days[7].Start.Equal(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)) || f64(days[7].Value.Value) != "3" {
		t.Errorf("7d series = %d buckets, last %v = %s; want 8 days, today 3", len(days), days[len(days)-1].Start,
			f64(days[len(days)-1].Value.Value))
	}
}

// TestBreakdownSF21: see SCENARIOS SF-21. Merged by project for every range, tokens by model, utilisation by host;
// any other dimension is rejected.
func TestBreakdownSF21(t *testing.T) {
	d := queryData()
	for _, r := range Ranges {
		t.Run("SF-21_merged_by_project_"+string(r), func(t *testing.T) {
			got := map[string]string{}
			for _, g := range Breakdown(MeasureMerged, DimProject, d, r.Window(queryNow).Whole()) {
				got[g.Key] = f64(g.Value.Value)
			}
			want := map[string]string{projA: "3", projB: "0"}
			if r == Range1h {
				want = map[string]string{projB: "0"}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("merged by project (-want +got):\n%s", diff)
			}
		})
	}
	w := Range24h.Window(queryNow).Whole()
	got := map[string]string{}
	for _, g := range Breakdown(MeasureTokens, DimModel, d, w) {
		got[g.Key] = f64(g.Value.Value)
	}
	for _, g := range Breakdown(MeasureSlotUtilisation, DimHost, d, w) {
		got[g.Key] = f64(g.Value.Value)
	}
	if diff := cmp.Diff(map[string]string{modelO: "1600", modelS: "3000", hostA: "0.5", hostB: "0"}, got); diff != "" {
		t.Errorf("tokens by model and utilisation by host (-want +got):\n%s", diff)
	}
	for _, tc := range []struct {
		m  Measure
		by string
	}{{MeasureSlotUtilisation, "project"}, {MeasureMerged, "host"}, {MeasureMerged, "model"}, {MeasureTokens, "stage"}} {
		if _, err := ParseDimension(tc.m, tc.by); !errors.Is(err, ErrUnknownDimension) {
			t.Errorf("ParseDimension(%s, %s) = %v; want ErrUnknownDimension", tc.m, tc.by, err)
		}
	}
}

// TestDrillSF22: see SCENARIOS SF-22. The drill-down lists exactly the samples behind every measure, worst first.
func TestDrillSF22(t *testing.T) {
	d := queryData()
	w := Window{From: ago(3 * time.Hour), To: queryNow}
	for _, m := range Measures {
		t.Run("SF-22_"+string(m), func(t *testing.T) {
			rows, err := Drill(m, d, w.Whole())
			if m == MeasureSlotUtilisation {
				if !errors.Is(err, ErrNoDrill) {
					t.Errorf("Drill(%s) = %v; want ErrNoDrill", m, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, r := range rows {
				n += r.Samples
			}
			if want := Compute(m, d, w.Whole()).Samples; n != want {
				t.Errorf("drill-down of %s has %d samples, the value %d", m, n, want)
			}
		})
	}
	ids := func(m Measure) []model.TaskID {
		rows, _ := Drill(m, d, w.Whole())
		var out []model.TaskID
		for _, r := range rows {
			out = append(out, r.TaskID)
		}
		return out
	}
	if diff := cmp.Diff([]model.TaskID{"a2", "a1"}, ids(MeasureCycleP85)); diff != "" {
		t.Errorf("cycle time drill-down, slowest first (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]model.TaskID{"a2", "a3", "a1"}, ids(MeasureZeroTouch)); diff != "" {
		t.Errorf("zero-touch drill-down, misses first (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]model.TaskID{"a2", "a1", "b1", ""}, ids(MeasureTokens)); diff != "" {
		t.Errorf("tokens drill-down, biggest first, unbound rows as one (-want +got):\n%s", diff)
	}
	bucket, _ := Drill(MeasureMerged, d, w.In(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), time.Hour))
	if len(bucket) != 2 {
		t.Errorf("drill-down of the 09:00 bucket = %+v; want a1 and a3", bucket)
	}
}
