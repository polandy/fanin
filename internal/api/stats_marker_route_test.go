package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/stats"
	"github.com/polandy/fanin/internal/store"
)

const markerParam = "marker"

const (
	routeMarkers = "stats/markers"
	routeCompare = "stats/compare"
)

// fakeMarkers keeps markers in memory.
type fakeMarkers struct {
	list []stats.Marker
	err  error
}

func (f *fakeMarkers) AddStatsMarker(_ context.Context, m stats.Marker) (stats.Marker, error) {
	if f.err != nil {
		return stats.Marker{}, f.err
	}
	if strings.TrimSpace(m.Label) == "" {
		return stats.Marker{}, store.ErrInvalid
	}
	m.ID = int64(len(f.list) + 1)
	if m.At.IsZero() {
		m.At = t0
	}
	f.list = append(f.list, m)
	return m, nil
}

func (f *fakeMarkers) StatsMarkers(_ context.Context, from, to time.Time) ([]stats.Marker, error) {
	var out []stats.Marker
	for _, m := range f.list {
		if (from.IsZero() || m.At.After(from)) && !m.At.After(to) {
			out = append(out, m)
		}
	}
	return out, f.err
}

func (f *fakeMarkers) StatsMarker(_ context.Context, id int64) (stats.Marker, error) {
	for _, m := range f.list {
		if m.ID == id {
			return m, nil
		}
	}
	return stats.Marker{}, store.ErrNotFound
}

func markerEnv(t *testing.T, f *fakeStatsReader, mk *fakeMarkers) *env {
	return newEnvConfig(t, func(c *Config) {
		c.StatsRead, c.StatsMarkers = f, mk
	})
}

func postMarker(t *testing.T, e *env, path, token, body string) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.srv.URL+apiPrefix+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf strings.Builder
	if _, err := io.Copy(&buf, resp.Body); err != nil {
		t.Fatal(err)
	}
	return reply{StatusCode: resp.StatusCode, Header: resp.Header, Body: []byte(buf.String())}
}

// TestStatsMarkerRoutesSF38: see SCENARIOS SF-38. POST needs the owner, creates a marker (kind default manual, time
// default now) and refuses a bad kind, an empty label or a bad time with 400; GET lists them.
func TestStatsMarkerRoutesSF38(t *testing.T) {
	mk := &fakeMarkers{}
	e := markerEnv(t, statsFixture(), mk)
	if r := postMarker(t, e, routeMarkers, "", `{"label":"x"}`); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST without token = %d; want 401", r.StatusCode)
	}
	if len(mk.list) != 0 {
		t.Fatal("an unauthorised POST wrote a marker")
	}
	r := postMarker(t, e, routeMarkers, ownerToken, `{"label":"soft task cap"}`)
	if r.StatusCode != http.StatusOK && r.StatusCode != http.StatusCreated {
		t.Fatalf("POST = %d %s", r.StatusCode, r.Body)
	}
	var created wire.StatsMarker
	if err := json.Unmarshal(r.Body, &created); err != nil || created.Kind != "manual" || created.Label != "soft task cap" || created.ID == 0 {
		t.Errorf("created = %+v, %v", created, err)
	}
	for _, bad := range []string{`{"label":""}`, `{"label":"x","kind":"deploy"}`, `{"label":"x","at":"yesterday"}`, `not json`} {
		if r := postMarker(t, e, routeMarkers, ownerToken, bad); r.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %s = %d; want 400", bad, r.StatusCode)
		}
	}
	var list wire.StatsMarkers
	if r := statsGet(t, e, "markers", url.Values{}, &list); r.StatusCode != http.StatusOK || len(list.Markers) != 1 {
		t.Errorf("GET = %d %+v; want 200 and the one marker", r.StatusCode, list)
	}
}

// TestStatsMarkerRoutesFailSF38: see SCENARIOS SF-38. An unreadable marker store is a 500, a missing one a 500 naming it.
func TestStatsMarkerRoutesFailSF38(t *testing.T) {
	mk := &fakeMarkers{err: context.DeadlineExceeded}
	e := markerEnv(t, statsFixture(), mk)
	if r := postMarker(t, e, routeMarkers, ownerToken, `{"label":"x"}`); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("POST on a failing store = %d; want 500", r.StatusCode)
	}
	if r := statsGet(t, e, "markers", url.Values{}, nil); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("GET on a failing store = %d; want 500", r.StatusCode)
	}
	e = newEnvConfig(t, func(c *Config) { c.StatsRead = statsFixture() })
	if r := statsGet(t, e, "markers", url.Values{}, nil); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("GET without the marker store = %d; want 500", r.StatusCode)
	}
}

// TestStatsCompareSF39: see SCENARIOS SF-39. The two sides meet at the marker and are equally long; every measure
// has its samples on both sides and is too_little_data below the configured minimum; the project mix is listed.
func TestStatsCompareSF39(t *testing.T) {
	mk := &fakeMarkers{list: []stats.Marker{{ID: 1, At: t0.Add(-35 * time.Minute), Kind: stats.MarkerRelease, Label: "fanind v2"}}}
	e := markerEnv(t, statsFixture(), mk)
	var out wire.StatsCompare
	r := statsGet(t, e, "compare", url.Values{markerParam: {"1"}, "window": {"1h"}}, &out)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("GET = %d %s", r.StatusCode, r.Body)
	}
	if out.Marker.ID != 1 || !out.Before.To.Equal(out.After.From) || !out.After.From.Equal(mk.list[0].At) {
		t.Errorf("windows = %+v / %+v; want them to meet at the marker", out.Before, out.After)
	}
	if out.Before.To.Sub(out.Before.From) != out.After.To.Sub(out.After.From) {
		t.Errorf("windows differ in length: %+v / %+v", out.Before, out.After)
	}
	var merged *wire.StatsCompareMetric
	for i, m := range out.Metrics {
		if m.Metric == string(stats.MeasureMerged) {
			merged = &out.Metrics[i]
		}
	}
	if merged == nil || merged.Before.Samples != 1 || merged.After.Samples != 1 || !merged.TooLittleData {
		t.Fatalf("merged = %+v; want 1 sample each side and too_little_data", merged)
	}
	if len(out.Metrics) != len(stats.Measures) {
		t.Errorf("%d metrics; want %d", len(out.Metrics), len(stats.Measures))
	}
	wantMix := []wire.StatsCompareProject{{Project: projAlpha, Before: 1, After: 1}, {Project: projBeta, Before: 0, After: 1}}
	if diff := cmp.Diff(wantMix, out.Projects); diff != "" {
		t.Errorf("project mix (-want +got):\n%s", diff)
	}
}

// TestStatsCompareBadSF39: see SCENARIOS SF-39. A missing or unknown marker, a bad window and a marker that has not
// elapsed are 4xx and read no data; an unreadable store is a 500.
func TestStatsCompareBadSF39(t *testing.T) {
	f := statsFixture()
	mk := &fakeMarkers{list: []stats.Marker{{ID: 1, At: t0.Add(-time.Hour)}, {ID: 2, At: t0.Add(time.Hour)}}}
	e := markerEnv(t, f, mk)
	for name, tc := range map[string]struct {
		q    url.Values
		want int
	}{
		"no marker":      {url.Values{}, http.StatusBadRequest},
		"bad marker":     {url.Values{markerParam: {"x"}}, http.StatusBadRequest},
		"unknown marker": {url.Values{markerParam: {"9"}}, http.StatusNotFound},
		"bad window":     {url.Values{markerParam: {"1"}, "window": {"3d"}}, http.StatusBadRequest},
		"future marker":  {url.Values{markerParam: {"2"}}, http.StatusBadRequest},
	} {
		if r := statsGet(t, e, "compare", tc.q, nil); r.StatusCode != tc.want {
			t.Errorf("%s: status = %d %s; want %d", name, r.StatusCode, r.Body, tc.want)
		}
	}
	if len(f.windows) != 0 {
		t.Errorf("a refused request read the stats: %v", f.windows)
	}
	f.err = context.DeadlineExceeded
	if r := statsGet(t, e, "compare", url.Values{markerParam: {"1"}}, nil); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("unreadable store = %d; want 500", r.StatusCode)
	}
}

// TestStatsSeriesMarkersSF38: see SCENARIOS SF-38. A series carries the markers inside its window.
func TestStatsSeriesMarkersSF38(t *testing.T) {
	mk := &fakeMarkers{list: []stats.Marker{{ID: 1, At: t0.Add(-30 * time.Minute), Kind: stats.MarkerConfig, Label: "in"},
		{ID: 2, At: t0.Add(-3 * time.Hour), Kind: stats.MarkerConfig, Label: "out"}}}
	e := markerEnv(t, statsFixture(), mk)
	var out wire.StatsSeries
	r := statsGet(t, e, routeSeries, url.Values{paramMetric: {"merged"}, paramRange: {"1h"}}, &out)
	if r.StatusCode != http.StatusOK || len(out.Markers) != 1 || out.Markers[0].Label != "in" {
		t.Errorf("series = %d markers %+v; want only the marker inside the window", r.StatusCode, out.Markers)
	}
}
