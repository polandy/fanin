package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/stats"
)

// Stats routes and parameters the tests call.
const (
	routeSummary   = "summary"
	routeSeries    = "series"
	routeBreakdown = "breakdown"
	routeTasks     = "tasks"
	routeHealth    = "health"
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
	data    stats.Data
	wm      stats.Watermark
	err     error
	windows [][2]time.Time
}

func (f *fakeStatsReader) StatsData(_ context.Context, from, to time.Time) (stats.Data, error) {
	f.windows = append(f.windows, [2]time.Time{from, to})
	return f.data, f.err
}

func (f *fakeStatsReader) StatsWatermark(context.Context) (stats.Watermark, error) {
	return f.wm, f.err
}

// statsFixture: alpha merged at the start of the 1h window and 30 minutes ago, beta canceled 10 minutes ago as dropped.
func statsFixture() *fakeStatsReader {
	quarter := 0.25
	return &fakeStatsReader{
		data: stats.Data{
			Tasks: []stats.TaskFacts{
				{TaskID: "edge", Project: projAlpha, Outcome: stats.OutcomeMerged, FinishedAt: t0.Add(-time.Hour), Runs: 1,
					Version: stats.FactsVersion},
				{TaskID: fastTask, Project: projAlpha, Outcome: stats.OutcomeMerged, FirstStartedAt: t0.Add(-50 * time.Minute),
					FinishedAt: t0.Add(-30 * time.Minute), Runs: 1, ZeroTouch: true, Version: stats.FactsVersion},
				{TaskID: "dropped", Project: projBeta, Outcome: stats.OutcomeCanceled, FinishedAt: t0.Add(-10 * time.Minute),
					Version: stats.FactsVersion, Legacy: true},
			},
			Tokens: []stats.TokenRow{
				{TaskID: fastTask, Project: projAlpha, Model: statsModel, At: t0.Add(-40 * time.Minute), Billable: 900, USD: &quarter},
				{Project: projBeta, Model: statsModel, At: t0.Add(-5 * time.Minute), Billable: 100},
			},
		},
		wm: stats.Watermark{LastSeq: 7, EventSeq: 9, FactsVersion: stats.FactsVersion},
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
		if f != nil {
			c.StatsRead = f
		}
	})
}

func metricOf(t *testing.T, s wire.StatsSummary, m stats.Measure) wire.StatsMetric {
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
	for _, r := range stats.Ranges {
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
			if !got.From.Equal(w.From) || !got.To.Equal(t0) || len(got.Metrics) != len(stats.Measures) {
				t.Errorf("summary %v..%v with %d metrics; want %v..%v with %d", got.From, got.To, len(got.Metrics),
					w.From, t0, len(stats.Measures))
			}
			merged := metricOf(t, got, stats.MeasureMerged)
			want := []any{2.0, 0.0}
			if r == stats.Range1h {
				want = []any{1.0, 1.0}
			}
			if diff := cmp.Diff(want, []any{num(merged.Value), num(merged.Previous)}); diff != "" {
				t.Errorf("merged now and before (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("SF-18_project_filter", func(t *testing.T) {
		var got wire.StatsSummary
		statsGet(t, statsEnv(t, statsFixture()), routeSummary, url.Values{paramRange: {string(stats.Range24h)}, paramProject: {projBeta}}, &got)
		tok := metricOf(t, got, stats.MeasureTokens)
		if num(metricOf(t, got, stats.MeasureMerged).Value) != 0.0 || num(tok.Value) != 100.0 || tok.USDEq != nil {
			t.Errorf("beta summary: merged %v, tokens %v usd %v; want 0, 100, null",
				num(metricOf(t, got, stats.MeasureMerged).Value), num(tok.Value), num(tok.USDEq))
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
		{"unknown_range_series", routeSeries, url.Values{paramRange: {"week"}, paramMetric: {string(stats.MeasureMerged)}}, "unknown range"},
		{"unknown_metric", "series", url.Values{paramMetric: {"velocity"}}, "metric: stats: unknown metric"},
		{"missing_metric", routeTasks, nil, "metric: stats: unknown metric"},
		{"unknown_by", routeBreakdown, url.Values{paramMetric: {string(stats.MeasureMerged)}, paramBy: {"host"}}, "by: stats: unsupported breakdown"},
		{"bucket_off_grid", routeTasks, url.Values{paramMetric: {string(stats.MeasureMerged)}, paramRange: {string(stats.Range24h)}, paramBucket: {"2026-03-04T04:30:00Z"}},
			"bucket: stats: bucket outside the range"},
		{"bucket_outside", routeTasks, url.Values{paramMetric: {string(stats.MeasureMerged)}, paramRange: {string(stats.Range1h)}, paramBucket: {"2026-03-03T04:00:00Z"}},
			"bucket: stats: bucket outside the range"},
		{"bucket_not_a_time", routeTasks, url.Values{paramMetric: {string(stats.MeasureMerged)}, paramBucket: {"yesterday"}}, "RFC 3339"},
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
		q := url.Values{paramMetric: {string(stats.MeasureMerged)}, paramBy: {"project"}}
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
		rng    stats.Range
		bucket string
		points int
		merges float64
	}{{stats.Range1h, stats.BucketHour, 2, 1}, {stats.Range2d, stats.BucketHour, 49, 2}, {stats.Range7d, stats.BucketDay, 8, 2},
		{stats.RangeToday, stats.BucketHour, 6, 2}} {
		t.Run("SF-20_"+string(tc.rng), func(t *testing.T) {
			var got wire.StatsSeries
			statsGet(t, statsEnv(t, statsFixture()), routeSeries, url.Values{paramMetric: {string(stats.MeasureMerged)}, paramRange: {string(tc.rng)}}, &got)
			var total float64
			for _, p := range got.Points {
				total += *p.Value
			}
			if got.Bucket != tc.bucket || len(got.Points) != tc.points || total != tc.merges {
				t.Errorf("series: %s buckets, %d points, %v merges; want %s, %d, %v", got.Bucket, len(got.Points), total,
					tc.bucket, tc.points, tc.merges)
			}
		})
	}
}

// TestStatsBreakdownSF21: see SCENARIOS SF-21. Merged per project for every range, a project without merges at 0.
func TestStatsBreakdownSF21(t *testing.T) {
	for _, r := range stats.Ranges {
		t.Run("SF-21_"+string(r), func(t *testing.T) {
			var got wire.StatsBreakdown
			statsGet(t, statsEnv(t, statsFixture()), routeBreakdown,
				url.Values{paramMetric: {string(stats.MeasureMerged)}, paramBy: {"project"}, paramRange: {string(r)}}, &got)
			keys := map[string]any{}
			for _, g := range got.Groups {
				keys[g.Key] = num(g.Value)
			}
			want := map[string]any{projAlpha: 2.0, projBeta: 0.0}
			if r == stats.Range1h {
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
	statsGet(t, e, routeTasks, url.Values{paramMetric: {"tokens"}, paramRange: {string(stats.Range1h)}}, &all)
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
	statsGet(t, e, routeTasks, url.Values{paramMetric: {string(stats.MeasureMerged)}, paramRange: {string(stats.Range1h)}, paramBucket: {start.Format(time.RFC3339)}}, &bucket)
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
	if diff := cmp.Diff([][2]time.Time{{t0.Add(-30 * stats.Day), t0}}, f.windows); diff != "" {
		t.Errorf("read windows (-want +got):\n%s", diff)
	}
	gaps := []wire.StatsGap{{Kind: "events_behind", Count: 2}, {Kind: "legacy_facts", Count: 1},
		{Kind: "unpriced_tokens", Count: 1}}
	if diff := cmp.Diff(gaps, got.Gaps); diff != "" || got.Behind != 2 || len(got.Coverage) != len(stats.Measures) {
		t.Errorf("health behind %d, %d coverage rows, gaps (-want +got):\n%s", got.Behind, len(got.Coverage), diff)
	}
}

// TestStatsResponsesMatchSchemasSF19: see SCENARIOS SF-19. Every stats response matches its OpenAPI schema.
func TestStatsResponsesMatchSchemasSF19(t *testing.T) {
	e := statsEnv(t, statsFixture())
	schemas := specSchemas(t)
	for _, tc := range []struct {
		route, schema string
		q             url.Values
	}{
		{routeSummary, "StatsSummary", url.Values{paramRange: {string(stats.Range24h)}}},
		{routeSeries, "StatsSeries", url.Values{paramMetric: {"tokens_per_merge"}, paramRange: {string(stats.RangeToday)}}},
		{routeBreakdown, "StatsBreakdown", url.Values{paramMetric: {"tokens"}, paramBy: {"model"}}},
		{routeTasks, "StatsTasks", url.Values{paramMetric: {"cycle_time_p85"}, paramRange: {string(stats.Range30d)}}},
		{routeHealth, "StatsHealth", nil},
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
	summary := func(t *testing.T, targets func() stats.Targets) wire.StatsSummary {
		t.Helper()
		e := newEnvConfig(t, func(c *Config) {
			c.StatsRead = statsFixture()
			c.StatsTargets = targets
		})
		var got wire.StatsSummary
		if resp := statsGet(t, e, routeSummary, url.Values{paramRange: {string(stats.Range24h)}}, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("summary = %d %s", resp.StatusCode, resp.Body)
		}
		return got
	}

	t.Run("SF-28_defaults_without_a_provider_and_too_little_data", func(t *testing.T) {
		got := summary(t, nil)
		cycle := metricOf(t, got, stats.MeasureCycleP50)
		if num(cycle.TargetMax) != 2700.0 || cycle.TargetMin != nil ||
			cycle.Status != string(stats.StatusTooLittleData) || cycle.Regressed {
			t.Errorf("cycle p50 = %+v", cycle)
		}
		if merged := metricOf(t, got, stats.MeasureMerged); merged.TargetMax != nil || merged.TargetMin != nil {
			t.Errorf("merged target = %v..%v, want none", num(merged.TargetMin), num(merged.TargetMax))
		}
		if got.SLE.TargetSeconds == nil || *got.SLE.TargetSeconds != 7200 || got.SLE.Percentile != 0.85 {
			t.Errorf("sle = %+v", got.SLE)
		}
	})

	t.Run("SF-28_configured_targets_judge_the_window", func(t *testing.T) {
		got := summary(t, func() stats.Targets {
			tg := stats.DefaultTargets()
			tg.Regression.MinSample = 1
			ten := 600.0
			tg.Bounds[stats.MeasureCycleP50] = stats.Bound{Max: &ten}
			return tg
		})
		cycle := metricOf(t, got, stats.MeasureCycleP50)
		if cycle.Status != string(stats.StatusMissed) || num(cycle.TargetMax) != 600.0 {
			t.Errorf("cycle p50 status %q target max %v, want missed over 600", cycle.Status, num(cycle.TargetMax))
		}
		if got.SLE.Met == nil || !*got.SLE.Met || num(got.SLE.ObservedSeconds) != 1200.0 || got.SLE.Samples != 1 {
			t.Errorf("sle = %+v, want met at 1200s over one sample", got.SLE)
		}
	})
}
