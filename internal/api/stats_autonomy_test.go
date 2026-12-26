package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

const byClass = string(model.DimClass)

// TestStatsAutonomyAU40: see SCENARIOS AU-40. The summary and the breakdown answer the three measures, by class
// and, for the refusals, by limit; the drill-down adds up to them.
func TestStatsAutonomyAU40(t *testing.T) {
	f := statsFixture()
	row := func(task model.TaskID, project string, m model.Measure, class, limit string, secs float64) model.AutonomyRow {
		return model.AutonomyRow{TaskID: task, Project: project, Measure: m, Class: class, Limit: limit, Seconds: secs,
			At: t0.Add(-10 * time.Minute)}
	}
	f.data.Autonomy = []model.AutonomyRow{
		row("a", projAlpha, model.MeasureAutoAnswers, "worker", "", 0),
		row("b", projBeta, model.MeasureAutoAnswers, "budget", "", 0),
		row("a", projAlpha, model.MeasureAutoRefusals, "worker", "class", 0),
		row("a", projAlpha, model.MeasureAutoRefusals, "secret", model.LimitNone, 0),
		row("a", projAlpha, model.MeasureOwnerWait, "secret", "", 100),
		row("b", projBeta, model.MeasureOwnerWait, "secret", "", 300),
	}
	for _, tc := range []struct {
		metric model.Measure
		by     string
		want   map[string]any
	}{
		{model.MeasureAutoAnswers, byClass, map[string]any{"worker": 1.0, "budget": 1.0}},
		{model.MeasureAutoAnswers, paramProject, map[string]any{projAlpha: 1.0, projBeta: 1.0}},
		{model.MeasureAutoRefusals, byClass, map[string]any{"worker": 1.0, "secret": 1.0}},
		{model.MeasureAutoRefusals, "limit", map[string]any{"class": 1.0, model.LimitNone: 1.0}},
		{model.MeasureOwnerWait, byClass, map[string]any{"secret": 200.0}},
		{model.MeasureOwnerWait, paramProject, map[string]any{projAlpha: 100.0, projBeta: 300.0}},
	} {
		t.Run("AU-40_"+string(tc.metric)+"_by_"+tc.by, func(t *testing.T) {
			q := url.Values{paramMetric: {string(tc.metric)}, paramBy: {tc.by}, paramRange: {string(model.Range1h)}}
			var got wire.StatsBreakdown
			if resp := statsGet(t, statsEnv(t, f), routeBreakdown, q, &got); resp.StatusCode != http.StatusOK {
				t.Fatalf("breakdown = %d %s", resp.StatusCode, resp.Body)
			}
			keys := map[string]any{}
			for _, g := range got.Groups {
				keys[g.Key] = num(g.Value)
			}
			if d := cmp.Diff(tc.want, keys); d != "" {
				t.Errorf("%s by %s (-want +got):\n%s", tc.metric, tc.by, d)
			}
		})
	}
	t.Run("AU-40_summary_and_drill_down", func(t *testing.T) {
		var sum wire.StatsSummary
		statsGet(t, statsEnv(t, f), routeSummary, url.Values{paramRange: {string(model.Range1h)}}, &sum)
		got := []any{num(metricOf(t, sum, model.MeasureAutoAnswers).Value),
			num(metricOf(t, sum, model.MeasureAutoRefusals).Value), num(metricOf(t, sum, model.MeasureOwnerWait).Value)}
		if d := cmp.Diff([]any{2.0, 2.0, 200.0}, got); d != "" {
			t.Errorf("summary (-want +got):\n%s", d)
		}
		var tasks wire.StatsTasks
		q := url.Values{paramMetric: {string(model.MeasureOwnerWait)}, paramRange: {string(model.Range1h)}}
		if resp := statsGet(t, statsEnv(t, f), routeTasks, q, &tasks); resp.StatusCode != http.StatusOK {
			t.Fatalf("tasks = %d %s", resp.StatusCode, resp.Body)
		}
		if len(tasks.Tasks) != 2 || tasks.Tasks[0].TaskID != "b" {
			t.Errorf("tasks = %+v; want b, the longest wait, first", tasks.Tasks)
		}
	})
}

// TestStatsAutonomyDimensionsAU40: see SCENARIOS AU-40. Only the refusals split by limit.
func TestStatsAutonomyDimensionsAU40(t *testing.T) {
	for _, tc := range []struct {
		metric model.Measure
		by     model.Dimension
		ok     bool
	}{
		{model.MeasureAutoRefusals, model.DimLimit, true},
		{model.MeasureAutoAnswers, model.DimLimit, false},
		{model.MeasureOwnerWait, model.DimClass, true},
		{model.MeasureMerged, model.DimClass, false},
	} {
		if _, err := model.ParseDimension(tc.metric, string(tc.by)); (err == nil) != tc.ok {
			t.Errorf("ParseDimension(%s, %s) = %v, want ok %v", tc.metric, tc.by, err, tc.ok)
		}
	}
}
