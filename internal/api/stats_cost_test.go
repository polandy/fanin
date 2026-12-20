package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

const (
	routeCost  = "cost"
	paramFrom  = "from"
	paramTo    = "to"
	paramTZ    = "tz"
	costFeeUSD = 300
)

// TestStatsWindowParamsSF51: see SCENARIOS SF-51. Every stats route takes from/to/tz and answers a bad window with a
// 400 that names the value and the fix.
func TestStatsWindowParamsSF51(t *testing.T) {
	routes := []string{routeSummary, routeSeries + "?metric=merged", routeBreakdown + "?metric=merged&by=project",
		routeTasks + "?metric=merged", routeView, routeCost, "token-cost"}
	for _, tc := range []struct {
		name string
		q    url.Values
		want string
	}{
		{"from_not_before_to", url.Values{paramFrom: {"2026-03-04T00:00:00Z"}, paramTo: {"2026-03-03T00:00:00Z"}}, "before to"},
		{"to_after_now", url.Values{paramFrom: {"2026-03-01T00:00:00Z"}, paramTo: {"2026-03-05T00:00:00Z"}}, "leave to out"},
		{"unparsable", url.Values{paramFrom: {"last week"}}, "RFC 3339"},
		{"unknown_tz", url.Values{paramTZ: {"Nowhere/City"}}, "Nowhere/City"},
		{"range_and_from", url.Values{paramRange: {"7d"}, paramFrom: {"2026-03-01T00:00:00Z"}}, "either range or from/to"},
		{"unknown_project", url.Values{paramProject: {projAlpha, "nosuch"}}, "nosuch"},
	} {
		for _, route := range routes {
			t.Run("SF-51_"+tc.name+"_"+strings.SplitN(route, "?", 2)[0], func(t *testing.T) {
				e := statsEnv(t, statsFixture())
				path, extra, _ := strings.Cut(route, "?")
				q := url.Values{}
				for k, v := range tc.q {
					q[k] = v
				}
				ev, err := url.ParseQuery(extra)
				if err != nil {
					t.Fatal(err)
				}
				for k, v := range ev {
					q[k] = v
				}
				resp := statsGet(t, e, path, q, nil)
				if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(resp.Body), tc.want) {
					t.Errorf("%s = %d %s; want 400 naming %q", route, resp.StatusCode, resp.Body, tc.want)
				}
			})
		}
	}
}

// TestStatsFromToSF51: see SCENARIOS SF-51 and SF-55. A from/to window answers its own span, tz and bucket, and
// data_from when it starts before the first ledger day.
func TestStatsFromToSF51(t *testing.T) {
	f := statsFixture()
	f.data.DataFrom = t0.Add(-2 * time.Hour).Truncate(model.Day)
	e := statsEnv(t, f)
	from := t0.Add(-10 * model.Day)
	var got wire.StatsSeries
	q := url.Values{paramMetric: {string(model.MeasureMerged)}, paramFrom: {from.Format(time.RFC3339)},
		paramTZ: {"Europe/Zurich"}}
	if resp := statsGet(t, e, routeSeries, q, &got); resp.StatusCode != http.StatusOK {
		t.Fatalf("series = %d %s", resp.StatusCode, resp.Body)
	}
	if got.Range != "" || !got.From.Equal(from) || !got.To.Equal(t0) || got.TZ != "Europe/Zurich" ||
		got.Bucket != string(model.BucketDay) || got.DataFrom == nil || !got.DataFrom.Equal(f.data.DataFrom) {
		t.Errorf("series %q %v..%v tz %s bucket %s data_from %v; want the from/to day series in Zurich", got.Range,
			got.From, got.To, got.TZ, got.Bucket, got.DataFrom)
	}
}

// TestStatsDataFromSF55: see SCENARIOS SF-55. The view always carries data_from; a window that starts after it does
// not.
func TestStatsDataFromSF55(t *testing.T) {
	f := statsFixture()
	f.data.DataFrom = t0.Add(-2 * time.Hour).Truncate(model.Day)
	e := statsEnv(t, f)
	var near wire.StatsSummary
	statsGet(t, e, routeSummary, url.Values{paramRange: {"1h"}}, &near)
	if near.DataFrom != nil {
		t.Errorf("SF-55: summary of 1h data_from = %v; want none, the window starts after it", near.DataFrom)
	}
	var view wire.StatsView
	statsGet(t, e, routeView, url.Values{paramRange: {"1h"}}, &view)
	if view.DataFrom == nil || !view.DataFrom.Equal(f.data.DataFrom) {
		t.Errorf("SF-55: view data_from = %v; want %v", view.DataFrom, f.data.DataFrom)
	}
}

// TestStatsProjectSetSF53: see SCENARIOS SF-53. A repeated project parameter is a set: its counts and tokens are the
// sum of the single-project answers; no project means all.
func TestStatsProjectSetSF53(t *testing.T) {
	e := statsEnv(t, statsFixture())
	value := func(q url.Values, m model.Measure) float64 {
		t.Helper()
		var s wire.StatsSummary
		q.Set(paramRange, "24h")
		if resp := statsGet(t, e, routeSummary, q, &s); resp.StatusCode != http.StatusOK {
			t.Fatalf("summary = %d %s", resp.StatusCode, resp.Body)
		}
		v := metricOf(t, s, m).Value
		if v == nil {
			return 0
		}
		return *v
	}
	for _, m := range []model.Measure{model.MeasureMerged, model.MeasureTokens} {
		set := value(url.Values{paramProject: {projAlpha, projBeta}}, m)
		a, b := value(url.Values{paramProject: {projAlpha}}, m), value(url.Values{paramProject: {projBeta}}, m)
		if set != a+b || set != value(url.Values{}, m) {
			t.Errorf("SF-53: %s of the set %v; want %v + %v and all", m, set, a, b)
		}
	}
	var s wire.StatsSummary
	statsGet(t, e, routeSummary, url.Values{paramProject: {projAlpha, projBeta}}, &s)
	if len(s.Projects) != 2 || s.Project != "" {
		t.Errorf("SF-53: projects %v project %q; want both and no single project", s.Projects, s.Project)
	}
}

// TestStatsCostSF56: see SCENARIOS SF-56 to SF-58. GET /api/v1/stats/cost answers paid against the API equivalent
// with prices, subscription and the live limits; the view carries the same answer; an unreadable store is a 500.
func TestStatsCostSF56(t *testing.T) {
	f := statsFixture()
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	e := newEnvConfig(t, func(c *Config) {
		c.Projects = fixed([]string{projAlpha, projBeta})
		c.StatsRead = f
		c.StatsCost = func() model.CostConfig {
			return model.CostConfig{
				Table: model.CostTable{Prices: []model.ListPrice{{Model: statsModel, From: day, Input: 5, Output: 25,
					Checked: day.AddDate(0, 2, 0)}}},
				Subscription: []model.Subscription{{From: day, MonthlyUSD: costFeeUSD}}}
		}
		c.UsageReadings = func() []model.UsageReading {
			return []model.UsageReading{{Kind: "claude", At: t0, Windows: []model.UsageWindow{{Name: "five_hour",
				UsedPct: 40, ResetsAt: t0.Add(time.Hour)}}}, {Kind: "codex", At: t0, Unknown: true}}
		}
	})
	var got wire.StatsCost
	if resp := statsGet(t, e, routeCost, url.Values{paramRange: {"24h"}}, &got); resp.StatusCode != http.StatusOK {
		t.Fatalf("cost = %d %s", resp.StatusCode, resp.Body)
	}
	if got.PaidUSD == nil || got.APIUSD != 0.25 || got.UnpricedRows != 1 || got.Factor == nil || got.Merged != 2 {
		t.Errorf("SF-56: paid %v api %v unpriced %d factor %v merged %d", got.PaidUSD, got.APIUSD, got.UnpricedRows,
			got.Factor, got.Merged)
	}
	if len(got.Prices) != 1 || got.Prices[0].Checked != "2026-03-01" || len(got.Subscription) != 1 ||
		got.Subscription[0].MonthlyUSD != costFeeUSD {
		t.Errorf("SF-56: prices %+v subscription %+v", got.Prices, got.Subscription)
	}
	if len(got.Top) != 1 || got.Top[0].TaskID != fastTask || got.Top[0].URL == "" {
		t.Errorf("SF-57: top %+v; want the fast task", got.Top)
	}
	if len(got.Limits) != 2 || got.Limits[1].Unknown != true || len(got.Limits[1].Windows) != 0 {
		t.Errorf("SF-58: limits %+v; want claude and an unknown codex without windows", got.Limits)
	}
	var view wire.StatsView
	statsGet(t, e, routeView, url.Values{paramRange: {"24h"}}, &view)
	if view.Cost.APIUSD != got.APIUSD || view.Cost.PaidUSD == nil || *view.Cost.PaidUSD != *got.PaidUSD {
		t.Errorf("SF-56: view cost %+v; want the cost route's answer", view.Cost)
	}
	plain := statsEnv(t, statsFixture())
	var none wire.StatsCost
	statsGet(t, plain, routeCost, url.Values{}, &none)
	if none.PaidUSD != nil || none.Factor != nil || none.Limits != nil {
		t.Errorf("SF-56: without config paid %v factor %v limits %v; want all absent", none.PaidUSD, none.Factor,
			none.Limits)
	}
	broken := statsFixture()
	broken.err = errors.New("disk gone")
	if resp := statsGet(t, statsEnv(t, broken), routeCost, url.Values{}, nil); resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("SF-56: unreadable store = %d; want 500", resp.StatusCode)
	}
}
