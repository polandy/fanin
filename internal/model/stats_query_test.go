package model

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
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
	return TaskFacts{TaskID: TaskID(id), Project: project, Outcome: OutcomeMerged, FinishedAt: at, Runs: 1}
}

// queryData: two merges of alpha, a cancel of beta, ledger rows, CI runs and slot hours within the last 2 hours.
func queryData() Data {
	return Data{
		Tasks: []TaskFacts{
			{TaskID: "a1", Project: projA, Outcome: OutcomeMerged, CreatedAt: ago(3 * time.Hour),
				FirstStartedAt: ago(2 * time.Hour), FinishedAt: ago(time.Hour), Runs: 1, ZeroTouch: true,
				FirstReview: ReviewReady, BillableTokens: 1000, USDEq: usd(1)},
			{TaskID: "a2", Project: projA, Outcome: OutcomeMerged, CreatedAt: ago(6 * time.Hour),
				FirstStartedAt: ago(5 * time.Hour), FinishedAt: ago(2 * time.Hour), Runs: 2,
				FirstReview: ReviewNotReady, BillableTokens: 3000, RealQuestions: 2},
			{TaskID: "a3", Project: projA, Outcome: OutcomeMerged, FinishedAt: ago(90 * time.Minute), Runs: 1,
				BillableTokens: 2000, USDEq: usd(2)},
			{TaskID: "b1", Project: projB, Outcome: OutcomeCanceled, FinishedAt: ago(30 * time.Minute),
				FirstReview: ReviewNotReady, RealQuestions: 1},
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
	oneThird  = "0.3333333333333333"
	half      = "0.5"
	oneIn24   = "0.041666666666666664"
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
		unit Bucket
	}{
		{string(RangeToday), time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), BucketHour},
		{"1h", ago(time.Hour), BucketHour},
		{"12h", ago(12 * time.Hour), BucketHour},
		{"24h", ago(24 * time.Hour), BucketHour},
		{"2d", ago(48 * time.Hour), BucketHour},
		{"7d", ago(7 * Day), BucketDay},
		{"30d", ago(30 * Day), BucketDay},
		{string(Range90d), ago(90 * Day), BucketWeek},
		{"", ago(7 * Day), BucketDay},
	} {
		t.Run("SF-18_range_"+tc.in, func(t *testing.T) {
			r, err := ParseRange(tc.in)
			if err != nil {
				t.Fatalf("ParseRange(%q): %v", tc.in, err)
			}
			w := r.Window(queryNow)
			if b := r.Span(queryNow, time.UTC).Bucket; !w.From.Equal(tc.from) || !w.To.Equal(queryNow) || b != tc.unit {
				t.Errorf("%q: window %v..%v unit %v; want %v..%v unit %v", tc.in, w.From, w.To, b, tc.from,
					queryNow, tc.unit)
			}
		})
	}
	for _, bad := range []string{"3d", "1H", "week", "365d"} {
		t.Run("SF-18_unknown_"+bad, func(t *testing.T) {
			_, err := ParseRange(bad)
			if !errors.Is(err, ErrUnknownRange) || !strings.Contains(err.Error(), "today, 1h, 12h, 24h, 2d, 7d, 30d, 90d") {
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
			sp := r.Span(queryNow, time.UTC)
			pts := Series(MeasureMerged, d, sp)
			last := pts[len(pts)-1]
			var total float64
			for _, p := range pts {
				total += *p.Value.Value
			}
			if total != 1 || f64(last.Value.Value) != "1" || !last.Start.Equal(sp.Bucket.start(queryNow, time.UTC)) {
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
		{MeasureFirstReview, oneThird, "1", noValue, 3},
		{MeasureZeroTouch, oneThird, "1", noValue, 3},
		{MeasureRunsPerMerge, "1.3333333333333333", "1", noValue, 3},
		{MeasureTokensPerMerge, "2000", "1", noValue, 3},
		{MeasureTokens, "4600", "1", noValue, 4},
		{MeasureRealQuestions, "3", "1", noValue, 2},
		{MeasureCIRed, half, "1", noValue, 4},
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
			if m == MeasureMerged || m == MeasureTokens || m == MeasureRealQuestions || m == MeasureOwnerInterventions || m == MeasureOwnerTouches || m == MeasureRedCauses || m == MeasureEscapedDefects ||
				m == MeasureArbiterRulings || m == MeasureArbiterAnswered || m == MeasureArbiterAgreed ||
				m == MeasureAutoAnswers || m == MeasureAutoRefusals {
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
	pts := Series(MeasureMerged, d, Range24h.Span(queryNow, time.UTC))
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
	days := Series(MeasureMerged, d, Range7d.Span(queryNow, time.UTC))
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
	if diff := cmp.Diff(map[string]string{modelO: "1600", modelS: "3000", hostA: half, hostB: "0"}, got); diff != "" {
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
			if m == MeasureSlotUtilisation || m == MeasurePeakWorkers || m == MeasureSlotOccupancy ||
				m == MeasureEscapesPer100 {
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
	ids := func(m Measure) []TaskID {
		rows, _ := Drill(m, d, w.Whole())
		var out []TaskID
		for _, r := range rows {
			out = append(out, r.TaskID)
		}
		return out
	}
	if diff := cmp.Diff([]TaskID{"a2", "a1"}, ids(MeasureCycleP85)); diff != "" {
		t.Errorf("cycle time drill-down, slowest first (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]TaskID{"a2", "a3", "a1"}, ids(MeasureZeroTouch)); diff != "" {
		t.Errorf("zero-touch drill-down, misses first (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]TaskID{"a2", "a1", "b1", ""}, ids(MeasureTokens)); diff != "" {
		t.Errorf("tokens drill-down, biggest first, unbound rows as one (-want +got):\n%s", diff)
	}
	bucket, err := Drill(MeasureMerged, d, Span{Window: w, Bucket: BucketHour}.In(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	if len(bucket) != 2 {
		t.Errorf("drill-down of the 09:00 bucket = %+v; want a1 and a3", bucket)
	}
}

// slotData: alpha and beta tasks with gate-return waits, PR open times, queued kinds and conflict nudges, held
// slot hours by class and host hours with a peak, within the last 3 hours.
func slotData() Data {
	h9, h10 := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	conflict := string(NudgeKindConflict)
	return Data{
		Tasks: []TaskFacts{
			{TaskID: "a1", Project: projA, Outcome: OutcomeMerged, FinishedAt: ago(time.Hour), FirstStartedAt: ago(2 * time.Hour),
				FirstGatingAt: ago(90 * time.Minute), SlotWaits: 1, ReturnSlotWaitSeconds: 300, PROpenedAt: ago(80 * time.Minute),
				PROpenSeconds: 1200, QueuedSeconds: 600, Nudges: map[string]int{conflict: 2},
				QueuedByKind: map[string]int64{string(WaitSlotsBusy): 600}},
			{TaskID: "a2", Project: projA, Outcome: OutcomeMerged, FinishedAt: ago(2 * time.Hour), FirstStartedAt: ago(3 * time.Hour),
				FirstGatingAt: ago(150 * time.Minute), QueuedSeconds: 60,
				QueuedByKind: map[string]int64{string(WaitSlotsBusy): 20, string(WaitPredecessor): 40}},
			{TaskID: "b1", Project: projB, Outcome: OutcomeMerged, FinishedAt: ago(30 * time.Minute), FirstStartedAt: ago(time.Hour),
				FirstGatingAt: ago(50 * time.Minute), SlotWaits: 2, ReturnSlotWaitSeconds: 900, PROpenedAt: ago(45 * time.Minute),
				PROpenSeconds: 900, QueuedSeconds: 0},
		},
		Slots: []SlotHour{
			{Hour: h9, Host: hostA, Busy: 3600, Available: 7200, Peak: 3},
			{Hour: h10, Host: hostA, Busy: 1800, Available: 3600, Peak: 1},
			{Hour: h10, Host: hostB, Available: 1800, Peak: 2},
		},
		Classes: []ClassHour{
			{Hour: h9, Project: projA, Class: ClassFresh, Busy: 3600},
			{Hour: h9, Project: projA, Class: ClassGateReturn, Busy: 1800},
			{Hour: h10, Project: projB, Class: ClassFixLane, Busy: 900},
		},
	}
}

// TestSlotMeasuresSF34: see SCENARIOS SF-34. The slot-wait, PR open, queued, conflict and occupancy measures, their
// breakdowns and the empty sample.
func TestSlotMeasuresSF34(t *testing.T) {
	w := Window{From: ago(3 * time.Hour), To: queryNow}
	for _, tc := range []struct {
		m            Measure
		value, cover string
		samples      int
	}{
		{MeasureReturnWaitP50, "300", twoThirds, 2},
		{MeasureReturnWaitP85, "900", twoThirds, 2},
		{MeasurePROpenP50, "900", twoThirds, 2},
		{MeasurePROpenP85, "1200", twoThirds, 2},
		{MeasureQueuedWait, "220", "1", 3},
		{MeasureConflictNudges, twoThirds, "1", 3},
		// 3600+1800 of the 09:00 hour and half of the 900 of the 10:00 hour, over the 3 hours.
		{MeasureSlotOccupancy, "0.5416666666666666", "1", 3},
		{MeasurePeakWorkers, "3", "1", 3},
	} {
		t.Run("SF-34_"+string(tc.m), func(t *testing.T) {
			v := Compute(tc.m, slotData(), w.Whole())
			got := []any{f64(v.Value), v.Samples, f64(v.Coverage)}
			if d := cmp.Diff([]any{tc.value, tc.samples, tc.cover}, got); d != "" {
				t.Errorf("Compute(%s) value, samples, coverage (-want +got):\n%s", tc.m, d)
			}
		})
	}
	t.Run("SF-34_no_wait_and_no_pr_is_null_not_zero", func(t *testing.T) {
		d := Data{Tasks: []TaskFacts{{TaskID: "a2", Project: projA, Outcome: OutcomeMerged, FinishedAt: ago(time.Hour),
			FirstStartedAt: ago(2 * time.Hour), FirstGatingAt: ago(90 * time.Minute)}}}
		for _, m := range []Measure{MeasureReturnWaitP50, MeasureReturnWaitP85, MeasurePROpenP50, MeasurePROpenP85} {
			if v := Compute(m, d, w.Whole()); v.Value != nil || v.Samples != 0 || f64(v.Coverage) != "0" {
				t.Errorf("%s = %s over %d samples, coverage %s; want nil, 0, 0", m, f64(v.Value), v.Samples, f64(v.Coverage))
			}
		}
	})
	t.Run("SF-34_project_filter", func(t *testing.T) {
		d := slotData().ForProjects([]string{projB})
		if v := Compute(MeasureSlotOccupancy, d, w.Whole()); f64(v.Value) != oneIn24 {
			t.Errorf("beta occupancy = %s, want 450/10800", f64(v.Value))
		}
		if v := Compute(MeasureReturnWaitP50, d, w.Whole()); f64(v.Value) != "900" {
			t.Errorf("beta return wait = %s, want 900", f64(v.Value))
		}
	})
	t.Run("SF-34_breakdowns", func(t *testing.T) {
		got := map[string]string{}
		for _, tc := range []struct {
			m  Measure
			by Dimension
		}{{MeasureSlotOccupancy, DimProject}, {MeasureSlotOccupancy, DimClass}, {MeasureQueuedWait, DimKind},
			{MeasurePeakWorkers, DimHost}, {MeasureReturnWaitP50, DimProject}} {
			for _, g := range Breakdown(tc.m, tc.by, slotData(), w.Whole()) {
				got[string(tc.m)+"/"+g.Key] = f64(g.Value.Value)
			}
		}
		want := map[string]string{
			"slot_occupancy/" + projA: half, "slot_occupancy/" + projB: oneIn24,
			"slot_occupancy/fresh": oneThird, "slot_occupancy/gate_return": "0.16666666666666666",
			"slot_occupancy/fix_lane": oneIn24,
			"queued_wait/slots_busy":  "310", "queued_wait/predecessor": "40",
			"peak_workers/" + hostA: "3", "peak_workers/" + hostB: "2",
			"return_slot_wait_p50/" + projA: "300", "return_slot_wait_p50/" + projB: "900",
		}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("breakdowns (-want +got):\n%s", d)
		}
	})
	t.Run("SF-34_dimensions", func(t *testing.T) {
		for _, tc := range []struct {
			m  Measure
			by string
			ok bool
		}{{MeasureSlotOccupancy, "class", true}, {MeasureSlotOccupancy, string(DimProject), true}, {MeasureQueuedWait, "kind", true},
			{MeasurePeakWorkers, "host", true}, {MeasurePeakWorkers, string(DimProject), false}, {MeasureMerged, "class", false},
			{MeasureMerged, "kind", false}} {
			if _, err := ParseDimension(tc.m, tc.by); (err == nil) != tc.ok {
				t.Errorf("ParseDimension(%s, %s) = %v; want ok %v", tc.m, tc.by, err, tc.ok)
			}
		}
	})
}
