package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS SF-100: POST /api/v1/tasks passes found_by to intake and the task read shows it.
func TestFoundBySF100(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-100_the_request_passes_found_by_to_intake", func(t *testing.T) {
		in := &fakeIntake{}
		_, c := startTaskAPI(t, in)
		if _, err := c.AddTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", FoundBy: "acceptance"}); err != nil {
			t.Fatalf("AddTask: %v", err)
		}
		if len(in.got) != 1 || in.got[0].FoundBy != model.FoundByAcceptance {
			t.Errorf("intake saw %+v; want found_by acceptance", in.got)
		}
	})
	t.Run("SF-100_the_task_read_shows_found_by", func(t *testing.T) {
		e := newEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t", Prompt: "t",
				Shape: model.ShapePR, FoundBy: model.FoundByAcceptance})
		})
		got, err := client.New(e.srv.URL, ownerToken, nil).Task(ctx, "t1")
		if err != nil || got.Task.FoundBy != string(model.FoundByAcceptance) {
			t.Errorf("Task = %+v, %v; want found_by acceptance", got.Task, err)
		}
	})
}

// see SCENARIOS SF-104 to SF-106: the summary and breakdown answer the escapes, covered_from names where the column
// starts, and an unreadable store is a 500.
func TestStatsEscapesSF104(t *testing.T) {
	escapes := func() *fakeStatsReader {
		f := statsFixture()
		f.data.Escapes = []model.EscapeRow{
			{TaskID: "f1", Project: projAlpha, FoundBy: model.FoundByCIMain, At: t0.Add(-20 * time.Minute)},
			{TaskID: "f2", Project: projBeta, FoundBy: model.FoundByAcceptance, At: t0.Add(-10 * time.Minute)},
		}
		f.data.EscapesFrom = t0.Add(-30 * time.Minute)
		return f
	}
	t.Run("SF-104_escaped_defects_counts_by_found_by", func(t *testing.T) {
		q := url.Values{paramMetric: {string(model.MeasureEscapedDefects)}, paramBy: {string(model.DimFoundBy)},
			paramRange: {string(model.Range1h)}}
		var got wire.StatsBreakdown
		if resp := statsGet(t, statsEnv(t, escapes()), routeBreakdown, q, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("breakdown = %d %s", resp.StatusCode, resp.Body)
		}
		keys := map[string]any{}
		for _, g := range got.Groups {
			keys[g.Key] = num(g.Value)
		}
		want := map[string]any{string(model.FoundByCIMain): 1.0, string(model.FoundByAcceptance): 1.0}
		if d := cmp.Diff(want, keys); d != "" {
			t.Errorf("escaped_defects by found_by (-want +got):\n%s", d)
		}
		if got.CoveredFrom == nil || !got.CoveredFrom.Equal(t0.Add(-30*time.Minute)) {
			t.Errorf("covered_from = %v; want 30 minutes ago", got.CoveredFrom)
		}
	})
	t.Run("SF-104_the_summary_carries_both_metrics_and_covered_from", func(t *testing.T) {
		var got wire.StatsSummary
		q := url.Values{paramRange: {string(model.Range1h)}}
		if resp := statsGet(t, statsEnv(t, escapes()), routeSummary, q, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("summary = %d %s", resp.StatusCode, resp.Body)
		}
		vals := map[string]any{}
		for _, m := range got.Metrics {
			vals[m.Metric] = num(m.Value)
		}
		// Two escapes over the one merge of the fixture's last hour.
		if vals[string(model.MeasureEscapedDefects)] != 2.0 || vals[string(model.MeasureEscapesPer100)] != 200.0 {
			t.Errorf("metrics = %v; want escaped_defects 2 and escapes_per_100_merges 200", vals)
		}
		if got.CoveredFrom == nil {
			t.Error("covered_from missing on a window that starts before it")
		}
	})
	t.Run("SF-104_the_series_carries_covered_from_when_the_window_starts_before_it", func(t *testing.T) {
		var got wire.StatsSeries
		q := url.Values{paramMetric: {string(model.MeasureEscapedDefects)}, paramRange: {string(model.Range1h)}}
		if resp := statsGet(t, statsEnv(t, escapes()), routeSeries, q, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("series = %d %s", resp.StatusCode, resp.Body)
		}
		if got.CoveredFrom == nil || !got.CoveredFrom.Equal(t0.Add(-30*time.Minute)) {
			t.Errorf("covered_from = %v; want 30 minutes ago", got.CoveredFrom)
		}
	})
	t.Run("SF-104_covered_from_is_absent_once_the_window_starts_after_it", func(t *testing.T) {
		f := escapes()
		f.data.EscapesFrom = t0.Add(-48 * time.Hour)
		var got wire.StatsSeries
		q := url.Values{paramMetric: {string(model.MeasureEscapedDefects)}, paramRange: {string(model.Range1h)}}
		if resp := statsGet(t, statsEnv(t, f), routeSeries, q, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("series = %d %s", resp.StatusCode, resp.Body)
		}
		if got.CoveredFrom != nil {
			t.Errorf("covered_from = %v; want none for a window inside the coverage", got.CoveredFrom)
		}
		if len(got.Points) == 0 {
			t.Error("series has no points; want the buckets of the hour")
		}
	})
	t.Run("SF-106_an_unreadable_store_is_a_500_not_a_zero", func(t *testing.T) {
		f := escapes()
		f.err = errors.New("no such table: tasks")
		resp := statsGet(t, statsEnv(t, f), routeSummary, url.Values{paramRange: {string(model.Range1h)}}, nil)
		if resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("summary = %d %s; want 500", resp.StatusCode, resp.Body)
		}
	})
}
