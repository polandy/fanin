package api

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// Stats routes and parameters the tests call.
const (
	routeSummary   = "summary"
	routeSeries    = "series"
	routeBreakdown = "breakdown"
	routeTasks     = "tasks"
	routeHealth    = "health"
	routeView      = "view"
	paramMetric    = "metric"
	paramRange     = "range"
	paramBy        = "by"
	paramBucket    = "bucket"
	paramProject   = "project"
	fastTask       = "fast"
	statsModel     = "opus"
)

// fakeStatsReader answers from fixed data and records the windows it was asked for.
type fakeStatsReader struct {
	data    model.Data
	wm      model.Watermark
	err     error
	windows [][2]time.Time
}

func (f *fakeStatsReader) StatsData(_ context.Context, from, to time.Time) (model.Data, error) {
	f.windows = append(f.windows, [2]time.Time{from, to})
	return f.data, f.err
}

func (f *fakeStatsReader) StatsWatermark(context.Context) (model.Watermark, error) {
	return f.wm, f.err
}

// statsFixture: alpha merged at the start of the 1h window and 30 minutes ago, beta canceled 10 minutes ago as dropped.
func statsFixture() *fakeStatsReader {
	quarter := 0.25
	return &fakeStatsReader{
		data: model.Data{
			Tasks: []model.TaskFacts{
				{TaskID: "edge", Project: projAlpha, Outcome: model.OutcomeMerged, FinishedAt: t0.Add(-time.Hour), Runs: 1,
					Version: model.FactsVersion},
				{TaskID: fastTask, Project: projAlpha, Outcome: model.OutcomeMerged, FirstStartedAt: t0.Add(-50 * time.Minute),
					FinishedAt: t0.Add(-30 * time.Minute), Runs: 1, ZeroTouch: true, Version: model.FactsVersion},
				{TaskID: "dropped", Project: projBeta, Outcome: model.OutcomeCanceled, FinishedAt: t0.Add(-10 * time.Minute),
					Version: model.FactsVersion, Legacy: true},
			},
			Tokens: []model.TokenRow{
				{TaskID: fastTask, Project: projAlpha, Model: statsModel, At: t0.Add(-40 * time.Minute), Billable: 900, USD: &quarter},
				{Project: projBeta, Model: statsModel, At: t0.Add(-5 * time.Minute), Billable: 100},
			},
		},
		wm: model.Watermark{LastSeq: 7, EventSeq: 9, FactsVersion: model.FactsVersion},
	}
}

func statsGet(t *testing.T, e *env, route string, q url.Values, into any) reply {
	t.Helper()
	resp := e.do(t, http.MethodGet, apiPrefix+"stats/"+route+"?"+q.Encode(), ownerToken, nil)
	if into != nil && resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(resp.Body, into); err != nil {
			t.Fatalf("decode %s: %v", route, err)
		}
	}
	return resp
}

func statsEnv(t *testing.T, f *fakeStatsReader) *env {
	return newEnvConfig(t, func(c *Config) {
		c.Projects = fixed([]string{projAlpha, projBeta, projGamma})
		if f != nil {
			c.StatsRead = f
		}
	})
}

func metricOf(t *testing.T, s wire.StatsSummary, m model.Measure) wire.StatsMetric {
	t.Helper()
	for _, x := range s.Metrics {
		if x.Metric == string(m) {
			return x
		}
	}
	t.Fatalf("summary lacks %s", m)
	return wire.StatsMetric{}
}

func num(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// TestStatsSummarySF18: see SCENARIOS SF-18. Every range reads (previous start, now] once and answers the current
// and previous value; the merge at the window start counts only before.
func TestStatsSummarySF18(t *testing.T) {
	for _, r := range model.Ranges {
		t.Run("SF-18_"+string(r), func(t *testing.T) {
			f := statsFixture()
			e := statsEnv(t, f)
			var got wire.StatsSummary
			if resp := statsGet(t, e, routeSummary, url.Values{paramRange: {string(r)}}, &got); resp.StatusCode != http.StatusOK {
				t.Fatalf("summary = %d %s", resp.StatusCode, resp.Body)
			}
			w := r.Window(t0)
			if diff := cmp.Diff([][2]time.Time{{w.Previous().From, t0}}, f.windows); diff != "" {
				t.Errorf("read windows (-want +got):\n%s", diff)
			}
			if !got.From.Equal(w.From) || !got.To.Equal(t0) || len(got.Metrics) != len(model.Measures) {
				t.Errorf("summary %v..%v with %d metrics; want %v..%v with %d", got.From, got.To, len(got.Metrics),
					w.From, t0, len(model.Measures))
			}
			merged := metricOf(t, got, model.MeasureMerged)
			want := []any{2.0, 0.0}
			if r == model.Range1h {
				want = []any{1.0, 1.0}
			}
			if diff := cmp.Diff(want, []any{num(merged.Value), num(merged.Previous)}); diff != "" {
				t.Errorf("merged now and before (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("SF-18_project_filter", func(t *testing.T) {
		var got wire.StatsSummary
		statsGet(t, statsEnv(t, statsFixture()), routeSummary, url.Values{paramRange: {string(model.Range24h)}, paramProject: {projBeta}}, &got)
		tok := metricOf(t, got, model.MeasureTokens)
		if num(metricOf(t, got, model.MeasureMerged).Value) != 0.0 || num(tok.Value) != 100.0 || tok.USDEq != nil {
			t.Errorf("beta summary: merged %v, tokens %v usd %v; want 0, 100, null",
				num(metricOf(t, got, model.MeasureMerged).Value), num(tok.Value), num(tok.USDEq))
		}
	})
}

// TestStatsBadParamsSF18: see SCENARIOS SF-18. A bad range, metric, by or bucket is a 400 that names the parameter
// and the valid values; the store is not read.
func TestStatsBadParamsSF18(t *testing.T) {
	for _, tc := range []struct {
		name, route string
		q           url.Values
		want        string
	}{
		{"unknown_range", routeSummary, url.Values{paramRange: {"3d"}}, "range: stats: unknown range \"3d\"; use one of today, 1h"},
		{"unknown_range_series", routeSeries, url.Values{paramRange: {"week"}, paramMetric: {string(model.MeasureMerged)}}, "unknown range"},
		{"unknown_metric", "series", url.Values{paramMetric: {"velocity"}}, "metric: stats: unknown metric"},
		{"missing_metric", routeTasks, nil, "metric: stats: unknown metric"},
		{"unknown_by", routeBreakdown, url.Values{paramMetric: {string(model.MeasureMerged)}, paramBy: {"host"}}, "by: stats: unsupported breakdown"},
		{"bucket_off_grid", routeTasks, url.Values{paramMetric: {string(model.MeasureMerged)}, paramRange: {string(model.Range24h)}, paramBucket: {"2026-03-04T04:30:00Z"}},
			"bucket: stats: bucket outside the range"},
		{"bucket_outside", routeTasks, url.Values{paramMetric: {string(model.MeasureMerged)}, paramRange: {string(model.Range1h)}, paramBucket: {"2026-03-03T04:00:00Z"}},
			"bucket: stats: bucket outside the range"},
		{"bucket_not_a_time", routeTasks, url.Values{paramMetric: {string(model.MeasureMerged)}, paramBucket: {"yesterday"}}, "RFC 3339"},
	} {
		t.Run("SF-18_"+tc.name, func(t *testing.T) {
			f := statsFixture()
			resp := statsGet(t, statsEnv(t, f), tc.route, tc.q, nil)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s?%s = %d, want 400", tc.route, tc.q.Encode(), resp.StatusCode)
			}
			if e := decodeError(t, resp); e.Code != wire.CodeBadRequest || !strings.Contains(e.Message, tc.want) {
				t.Errorf("error = %+v; want bad_request containing %q", e, tc.want)
			}
			if len(f.windows) != 0 {
				t.Errorf("store read %v on a bad request", f.windows)
			}
		})
	}
	t.Run("SF-22_no_drill_for_utilisation", func(t *testing.T) {
		resp := statsGet(t, statsEnv(t, statsFixture()), routeTasks, url.Values{paramMetric: {"slot_utilisation"}}, nil)
		if e := decodeError(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(e.Message, "drill-down") {
			t.Errorf("tasks of slot_utilisation = %d %+v; want 400 naming the drill-down", resp.StatusCode, e)
		}
	})
}

// TestStatsStoreFailsSF19: see SCENARIOS SF-19. An unreadable store or a fanind without the reader is a 500, never
// an empty answer.
func TestStatsStoreFailsSF19(t *testing.T) {
	for _, route := range []string{routeSummary, routeSeries, routeBreakdown, routeTasks, routeHealth} {
		q := url.Values{paramMetric: {string(model.MeasureMerged)}, paramBy: {"project"}}
		t.Run("SF-19_store_error_"+route, func(t *testing.T) {
			f := statsFixture()
			f.err = errors.New("disk I/O error")
			resp := statsGet(t, statsEnv(t, f), route, q, nil)
			if e := decodeError(t, resp); resp.StatusCode != http.StatusInternalServerError || !strings.Contains(e.Message, "disk I/O") {
				t.Errorf("%s = %d %+v; want 500 with the cause", route, resp.StatusCode, e)
			}
		})
		t.Run("SF-19_no_reader_"+route, func(t *testing.T) {
			resp := statsGet(t, statsEnv(t, nil), route, q, nil)
			if e := decodeError(t, resp); resp.StatusCode != http.StatusInternalServerError || !strings.Contains(e.Message, "StatsRead") {
				t.Errorf("%s = %d %+v; want 500 naming StatsRead", route, resp.StatusCode, e)
			}
		})
	}
}

// TestStatsSeriesSF20: see SCENARIOS SF-20. Hour buckets up to 2d, day buckets above, the merge in its bucket.
func TestStatsSeriesSF20(t *testing.T) {
	for _, tc := range []struct {
		rng    model.Range
		bucket model.Bucket
		points int
		merges float64
	}{{model.Range1h, model.BucketHour, 2, 1}, {model.Range2d, model.BucketHour, 49, 2}, {model.Range7d, model.BucketDay, 8, 2},
		{model.RangeToday, model.BucketHour, 6, 2}} {
		t.Run("SF-20_"+string(tc.rng), func(t *testing.T) {
			var got wire.StatsSeries
			statsGet(t, statsEnv(t, statsFixture()), routeSeries, url.Values{paramMetric: {string(model.MeasureMerged)}, paramRange: {string(tc.rng)}}, &got)
			var total float64
			for _, p := range got.Points {
				total += *p.Value
			}
			if got.Bucket != string(tc.bucket) || len(got.Points) != tc.points || total != tc.merges {
				t.Errorf("series: %s buckets, %d points, %v merges; want %s, %d, %v", got.Bucket, len(got.Points), total,
					tc.bucket, tc.points, tc.merges)
			}
		})
	}
}

// TestStatsBreakdownSF21: see SCENARIOS SF-21. Merged per project for every range, a project without merges at 0.
func TestStatsBreakdownSF21(t *testing.T) {
	for _, r := range model.Ranges {
		t.Run("SF-21_"+string(r), func(t *testing.T) {
			var got wire.StatsBreakdown
			statsGet(t, statsEnv(t, statsFixture()), routeBreakdown,
				url.Values{paramMetric: {string(model.MeasureMerged)}, paramBy: {"project"}, paramRange: {string(r)}}, &got)
			keys := map[string]any{}
			for _, g := range got.Groups {
				keys[g.Key] = num(g.Value)
			}
			want := map[string]any{projAlpha: 2.0, projBeta: 0.0}
			if r == model.Range1h {
				want[projAlpha] = 1.0
			}
			if diff := cmp.Diff(want, keys); diff != "" {
				t.Errorf("merged by project (-want +got):\n%s", diff)
			}
		})
	}
}

// TestStatsTasksSF22: see SCENARIOS SF-22. The drill-down lists the tasks behind the number with their page links;
// a bucket narrows it.
func TestStatsTasksSF22(t *testing.T) {
	e := statsEnv(t, statsFixture())
	var all wire.StatsTasks
	statsGet(t, e, routeTasks, url.Values{paramMetric: {"tokens"}, paramRange: {string(model.Range1h)}}, &all)
	quarter := 0.25
	want := []wire.StatsTask{
		{TaskID: fastTask, Project: projAlpha, URL: "/#/task/fast", Value: ptrF(900), Samples: 1, USDEq: &quarter},
		{Project: projBeta, Value: ptrF(100), Samples: 1},
	}
	if diff := cmp.Diff(want, all.Tasks); diff != "" {
		t.Errorf("token drill-down (-want +got):\n%s", diff)
	}
	var bucket wire.StatsTasks
	start := t0.Add(-time.Hour).Truncate(time.Hour)
	statsGet(t, e, routeTasks, url.Values{paramMetric: {string(model.MeasureMerged)}, paramRange: {string(model.Range1h)}, paramBucket: {start.Format(time.RFC3339)}}, &bucket)
	if len(bucket.Tasks) != 1 || bucket.Tasks[0].TaskID != fastTask || !bucket.From.Equal(t0.Add(-time.Hour)) ||
		!bucket.To.Equal(start.Add(time.Hour)) {
		t.Errorf("bucket drill-down = %+v; want fast in the clipped first hour", bucket)
	}
}

func ptrF(v float64) *float64 { return &v }

// TestStatsHealthSF23: see SCENARIOS SF-23. The health route reports the watermark lag, coverage per metric and
// the gaps over 30 days.
func TestStatsHealthSF23(t *testing.T) {
	f := statsFixture()
	var got wire.StatsHealth
	statsGet(t, statsEnv(t, f), routeHealth, nil, &got)
	if diff := cmp.Diff([][2]time.Time{{t0.Add(-30 * model.Day), t0}}, f.windows); diff != "" {
		t.Errorf("read windows (-want +got):\n%s", diff)
	}
	gaps := []wire.StatsGap{{Kind: "events_behind", Count: 2}, {Kind: "legacy_facts", Count: 1},
		{Kind: "unpriced_tokens", Count: 1}}
	if diff := cmp.Diff(gaps, got.Gaps); diff != "" || got.Behind != 2 || len(got.Coverage) != len(model.Measures) {
		t.Errorf("health behind %d, %d coverage rows, gaps (-want +got):\n%s", got.Behind, len(got.Coverage), diff)
	}
}

// TestStatsHealthGapsSF72: see SCENARIOS SF-72.
func TestStatsHealthGapsSF72(t *testing.T) {
	gapsOf := func(t *testing.T, f *fakeStatsReader) map[string]int64 {
		t.Helper()
		var got wire.StatsHealth
		if resp := statsGet(t, statsEnv(t, f), routeHealth, nil, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("health = %d %s", resp.StatusCode, resp.Body)
		}
		out := map[string]int64{}
		for _, g := range got.Gaps {
			out[g.Kind] = g.Count
		}
		return out
	}
	want := func(t *testing.T, got map[string]int64, extra map[string]int64) {
		t.Helper()
		base := map[string]int64{"events_behind": 2, "legacy_facts": 1}
		maps.Copy(base, extra)
		if diff := cmp.Diff(base, got); diff != "" {
			t.Errorf("gaps (-want +got):\n%s", diff)
		}
	}

	t.Run("SF-72_health_no_prices", func(t *testing.T) {
		f := statsFixture()
		for i := range f.data.Tokens {
			f.data.Tokens[i].USD = nil
		}
		want(t, gapsOf(t, f), map[string]int64{"no_prices": 2})
	})

	t.Run("SF-72_health_some_unpriced", func(t *testing.T) {
		f := statsFixture()
		f.data.Tokens = append(f.data.Tokens, f.data.Tokens[0])
		want(t, gapsOf(t, f), map[string]int64{"unpriced_tokens": 1})
	})

	t.Run("SF-72_health_busy_unknown", func(t *testing.T) {
		f := slotFixture()
		hour := f.data.Classes[0].Hour
		f.data.Slots = []model.SlotHour{
			{Hour: hour, Host: "h1", Available: 3600},
			{Hour: hour.Add(-time.Hour), Host: "h1", Available: 3600},
		}
		want(t, gapsOf(t, f), map[string]int64{"unpriced_tokens": 1, "busy_unknown": 2})

		f.data.Slots[1].Busy = 1
		want(t, gapsOf(t, f), map[string]int64{"unpriced_tokens": 1})

		f.data.Slots[1].Busy = 0
		f.data.Classes = nil
		want(t, gapsOf(t, f), map[string]int64{"unpriced_tokens": 1})
	})

	t.Run("SF-72_health_store_error_is_500", func(t *testing.T) {
		f := statsFixture()
		f.err = errors.New("database is locked")
		resp := statsGet(t, statsEnv(t, f), routeHealth, nil, nil)
		if e := decodeError(t, resp); resp.StatusCode != http.StatusInternalServerError || !strings.Contains(e.Message, "database is locked") {
			t.Errorf("health = %d %+v; want 500 with the cause", resp.StatusCode, e)
		}
	})
}

// TestStatsResponsesMatchSchemasSF19: see SCENARIOS SF-19. Every stats response matches its OpenAPI schema.
func TestStatsResponsesMatchSchemasSF19(t *testing.T) {
	e := statsEnv(t, statsFixture())
	schemas := specSchemas(t)
	for _, tc := range []struct {
		route, schema string
		q             url.Values
	}{
		{routeSummary, "StatsSummary", url.Values{paramRange: {string(model.Range24h)}}},
		{routeSeries, "StatsSeries", url.Values{paramMetric: {"tokens_per_merge"}, paramRange: {string(model.RangeToday)}}},
		{routeBreakdown, "StatsBreakdown", url.Values{paramMetric: {"tokens"}, paramBy: {"model"}}},
		{routeTasks, "StatsTasks", url.Values{paramMetric: {"cycle_time_p85"}, paramRange: {string(model.Range30d)}}},
		{routeHealth, "StatsHealth", nil},
		{routeView, "StatsView", url.Values{paramRange: {string(model.Range7d)}}},
	} {
		t.Run(tc.schema, func(t *testing.T) {
			var v any
			if resp := statsGet(t, e, tc.route, tc.q, &v); resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d %s", tc.route, resp.StatusCode, resp.Body)
			}
			if msg := validate(schemas, map[string]any{refKey: schemaPre + tc.schema}, v, "$"); msg != "" {
				t.Errorf("GET stats/%s against %s: %s; fix the schema in %s or the handler", tc.route, tc.schema, msg,
					openAPIPath)
			}
		})
	}
}

// TestStatsSummarySF28: see SCENARIOS SF-28. Targets, status and the service level expectation come from the
// configured targets; without any the defaults apply.
func TestStatsSummarySF28(t *testing.T) {
	summary := func(t *testing.T, targets func() model.Targets) wire.StatsSummary {
		t.Helper()
		e := newEnvConfig(t, func(c *Config) {
			c.StatsRead = statsFixture()
			c.StatsTargets = targets
		})
		var got wire.StatsSummary
		if resp := statsGet(t, e, routeSummary, url.Values{paramRange: {string(model.Range24h)}}, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("summary = %d %s", resp.StatusCode, resp.Body)
		}
		return got
	}

	t.Run("SF-28_defaults_without_a_provider_and_too_little_data", func(t *testing.T) {
		got := summary(t, nil)
		cycle := metricOf(t, got, model.MeasureCycleP50)
		if num(cycle.TargetMax) != 2700.0 || cycle.TargetMin != nil ||
			cycle.Status != string(model.StatusTooLittleData) || cycle.Regressed {
			t.Errorf("cycle p50 = %+v", cycle)
		}
		if merged := metricOf(t, got, model.MeasureMerged); merged.TargetMax != nil || merged.TargetMin != nil {
			t.Errorf("merged target = %v..%v, want none", num(merged.TargetMin), num(merged.TargetMax))
		}
		if got.SLE.TargetSeconds == nil || *got.SLE.TargetSeconds != 7200 || got.SLE.Percentile != 0.85 {
			t.Errorf("sle = %+v", got.SLE)
		}
	})

	t.Run("SF-28_configured_targets_judge_the_window", func(t *testing.T) {
		got := summary(t, func() model.Targets {
			tg := model.DefaultTargets()
			tg.Regression.MinSample = 1
			ten := 600.0
			tg.Bounds[model.MeasureCycleP50] = model.Bound{Max: &ten}
			return tg
		})
		cycle := metricOf(t, got, model.MeasureCycleP50)
		if cycle.Status != string(model.StatusMissed) || num(cycle.TargetMax) != 600.0 {
			t.Errorf("cycle p50 status %q target max %v, want missed over 600", cycle.Status, num(cycle.TargetMax))
		}
		if got.SLE.Met == nil || !*got.SLE.Met || num(got.SLE.ObservedSeconds) != 1200.0 || got.SLE.Samples != 1 {
			t.Errorf("sle = %+v, want met at 1200s over one sample", got.SLE)
		}
	})
}

// slotFixture adds slot waits, a PR open time, queued kinds, conflict nudges and held class hours to statsFixture:
// alpha's fast task waited 120s for a slot, kept its PR open 900s and queued 60s on busy slots; each project held
// 1800s in the hour before t0's.
func slotFixture() *fakeStatsReader {
	f := statsFixture()
	fast := &f.data.Tasks[1]
	fast.FirstGatingAt, fast.SlotWaits, fast.ReturnSlotWaitSeconds = t0.Add(-45*time.Minute), 1, 120
	fast.PROpenedAt, fast.PROpenSeconds = t0.Add(-45*time.Minute), 900
	fast.QueuedSeconds, fast.QueuedByKind = 60, map[string]int64{"slots_busy": 60}
	fast.Nudges = map[string]int{"conflict": 2}
	hour := t0.Truncate(time.Hour).Add(-time.Hour)
	f.data.Classes = []model.ClassHour{
		{Hour: hour, Project: projAlpha, Class: model.ClassFresh, Busy: 1800},
		{Hour: hour, Project: projBeta, Class: model.ClassGateReturn, Busy: 1800},
	}
	return f
}

// TestStatsSlotMetricsSF34: see SCENARIOS SF-34. The summary answers the slot and wait metrics, null without a
// sample; the project filter narrows them and the class and kind breakdowns split them.
func TestStatsSlotMetricsSF34(t *testing.T) {
	newMetrics := []model.Measure{model.MeasureReturnWaitP50, model.MeasureReturnWaitP85, model.MeasurePROpenP50,
		model.MeasurePROpenP85, model.MeasureQueuedWait, model.MeasureConflictNudges, model.MeasureSlotOccupancy,
		model.MeasurePeakWorkers}
	summary := func(t *testing.T, f *fakeStatsReader, project string) map[string]any {
		t.Helper()
		q := url.Values{paramRange: {string(model.Range24h)}}
		if project != "" {
			q.Set(paramProject, project)
		}
		var got wire.StatsSummary
		if resp := statsGet(t, statsEnv(t, f), routeSummary, q, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("summary = %d %s", resp.StatusCode, resp.Body)
		}
		out := map[string]any{}
		for _, m := range newMetrics {
			out[string(m)] = num(metricOf(t, got, m).Value)
		}
		return out
	}
	t.Run("SF-34_empty_samples_are_null_not_zero", func(t *testing.T) {
		f := statsFixture()
		f.data.Tasks = nil
		want := map[string]any{}
		for _, m := range newMetrics {
			want[string(m)] = nil
		}
		if d := cmp.Diff(want, summary(t, f, "")); d != "" {
			t.Errorf("empty summary (-want +got):\n%s", d)
		}
	})
	t.Run("SF-34_values_and_project_filter", func(t *testing.T) {
		want := map[string]any{"return_slot_wait_p50": 120.0, "return_slot_wait_p85": 120.0,
			"pr_open_time_p50": 900.0, "pr_open_time_p85": 900.0, "queued_wait": 60.0,
			"conflict_nudges_per_merge": 1.0, "slot_occupancy": 3600.0 / 86400, "peak_workers": nil}
		if d := cmp.Diff(want, summary(t, slotFixture(), "")); d != "" {
			t.Errorf("summary (-want +got):\n%s", d)
		}
		want = map[string]any{"return_slot_wait_p50": nil, "return_slot_wait_p85": nil, "pr_open_time_p50": nil,
			"pr_open_time_p85": nil, "queued_wait": nil, "conflict_nudges_per_merge": nil, "slot_occupancy": 1800.0 / 86400,
			"peak_workers": nil}
		if d := cmp.Diff(want, summary(t, slotFixture(), projBeta)); d != "" {
			t.Errorf("beta summary (-want +got):\n%s", d)
		}
	})
	for _, tc := range []struct {
		m    model.Measure
		by   string
		want map[string]any
	}{
		{model.MeasureSlotOccupancy, "class", map[string]any{"fresh": 1800.0 / 86400, "gate_return": 1800.0 / 86400}},
		{model.MeasureSlotOccupancy, paramProject, map[string]any{projAlpha: 1800.0 / 86400, projBeta: 1800.0 / 86400}},
		{model.MeasureQueuedWait, byKind, map[string]any{"slots_busy": 60.0}},
	} {
		t.Run("SF-34_"+string(tc.m)+"_by_"+tc.by, func(t *testing.T) {
			var got wire.StatsBreakdown
			resp := statsGet(t, statsEnv(t, slotFixture()), routeBreakdown, url.Values{paramMetric: {string(tc.m)},
				paramBy: {tc.by}, paramRange: {string(model.Range24h)}}, &got)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("breakdown = %d %s", resp.StatusCode, resp.Body)
			}
			keys := map[string]any{}
			for _, g := range got.Groups {
				keys[g.Key] = num(g.Value)
			}
			if d := cmp.Diff(tc.want, keys); d != "" {
				t.Errorf("%s by %s (-want +got):\n%s", tc.m, tc.by, d)
			}
		})
	}
}

// TestStatsViewSF44: see SCENARIOS SF-44. GET /api/v1/stats/view reads the store once over the widest window its parts
// need and answers the summary, the health and the full view's breakdowns exactly as their own routes do.
func TestStatsViewSF44(t *testing.T) {
	for _, tc := range []struct {
		name string
		q    url.Values
	}{
		{"7d", url.Values{paramRange: {string(model.Range7d)}}},
		{"1h_beta", url.Values{paramRange: {string(model.Range1h)}, paramProject: {projBeta}}},
		{"30d", url.Values{paramRange: {string(model.Range30d)}}},
	} {
		t.Run("SF-44_"+tc.name, func(t *testing.T) {
			f := statsFixture()
			e := statsEnv(t, f)
			var view wire.StatsView
			if resp := statsGet(t, e, routeView, tc.q, &view); resp.StatusCode != http.StatusOK {
				t.Fatalf("view = %d %s", resp.StatusCode, resp.Body)
			}
			rng, err := model.ParseRange(tc.q.Get(paramRange))
			if err != nil {
				t.Fatal(err)
			}
			w := rng.Window(t0)
			from := min(w.Previous().From.UnixNano(), model.HealthRange.Window(t0).From.UnixNano())
			if diff := cmp.Diff([][2]time.Time{{time.Unix(0, from).UTC(), t0}}, f.windows); diff != "" {
				t.Errorf("store reads of one view (-want +got):\n%s", diff)
			}
			var summary wire.StatsSummary
			statsGet(t, e, routeSummary, tc.q, &summary)
			if diff := cmp.Diff(summary, view.Summary); diff != "" {
				t.Errorf("view summary (-summary route +view):\n%s", diff)
			}
			var health wire.StatsHealth
			statsGet(t, e, routeHealth, tc.q, &health)
			if diff := cmp.Diff(health, view.Health); diff != "" {
				t.Errorf("view health (-health route +view):\n%s", diff)
			}
			if len(view.Breakdowns) != len(statsViewBreakdowns) {
				t.Fatalf("view has %d breakdowns; want %d", len(view.Breakdowns), len(statsViewBreakdowns))
			}
			for i, b := range statsViewBreakdowns {
				q := url.Values{paramMetric: {string(b.metric)}, paramBy: {string(b.by)}}
				for k, v := range tc.q {
					q[k] = v
				}
				var one wire.StatsBreakdown
				if resp := statsGet(t, e, routeBreakdown, q, &one); resp.StatusCode != http.StatusOK {
					t.Fatalf("breakdown %s by %s = %d %s", b.metric, b.by, resp.StatusCode, resp.Body)
				}
				if diff := cmp.Diff(one, view.Breakdowns[i]); diff != "" {
					t.Errorf("view breakdown %s by %s (-breakdown route +view):\n%s", b.metric, b.by, diff)
				}
			}
		})
	}
}

// TestStatsViewStoreFailsSF44: see SCENARIOS SF-44. An unreadable store is a 500, never a partial view.
func TestStatsViewStoreFailsSF44(t *testing.T) {
	f := statsFixture()
	f.err = errors.New("disk gone")
	if resp := statsGet(t, statsEnv(t, f), routeView, nil, nil); resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("view on a broken store = %d %s; want 500", resp.StatusCode, resp.Body)
	}
}

// TestStatsBreakdownProjectSF62: see SCENARIOS SF-62. Another project's tokens and runs never reach a narrowed split.
func TestStatsBreakdownProjectSF62(t *testing.T) {
	const foreign, otherModel = "foreign", "other"
	f := &fakeStatsReader{data: model.Data{
		Tasks: []model.TaskFacts{
			{TaskID: "own", Project: projAlpha, Outcome: model.OutcomeMerged, FinishedAt: t0.Add(-time.Minute), Runs: 1,
				BillableTokens: 10, RunShares: []model.RunShare{{Model: statsModel, Tokens: 10}}},
			{TaskID: foreign, Project: projBeta, Outcome: model.OutcomeMerged, FinishedAt: t0.Add(-time.Minute), Runs: 9,
				BillableTokens: 5000, RunShares: []model.RunShare{{Model: statsModel, Tokens: 4000}, {Model: otherModel, Tokens: 1000}}},
		},
		Tokens: []model.TokenRow{
			{TaskID: "own", Project: projAlpha, Model: statsModel, At: t0.Add(-time.Minute), Billable: 10},
			{TaskID: foreign, Project: projBeta, Model: statsModel, At: t0.Add(-time.Minute), Billable: 4000},
			{TaskID: foreign, Project: projBeta, Model: otherModel, At: t0.Add(-time.Minute), Billable: 1000},
		},
	}}
	for _, tc := range []struct {
		m    model.Measure
		want float64
	}{{model.MeasureTokens, 10}, {model.MeasureTokensPerMerge, 10}, {model.MeasureRunsPerMerge, 1}} {
		t.Run("SF-62_"+string(tc.m), func(t *testing.T) {
			var got wire.StatsBreakdown
			statsGet(t, statsEnv(t, f), routeBreakdown, url.Values{paramMetric: {string(tc.m)},
				paramBy: {string(model.DimModel)}, "project": {projAlpha}}, &got)
			keys := map[string]any{}
			for _, g := range got.Groups {
				keys[g.Key] = num(g.Value)
			}
			if diff := cmp.Diff(map[string]any{statsModel: tc.want}, keys); diff != "" {
				t.Errorf("%s by model for %s (-want +got):\n%s", tc.m, projAlpha, diff)
			}
		})
	}
}
