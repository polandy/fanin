package api

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

type fakeCacheLoss struct {
	rows []model.CacheLoss
	err  error
	win  [2]time.Time
}

func (f *fakeCacheLoss) CacheLosses(_ context.Context, from, to time.Time) ([]model.CacheLoss, error) {
	f.win = [2]time.Time{from, to}
	return f.rows, f.err
}

func cacheLossEnv(t *testing.T, f *fakeCacheLoss) *env {
	t.Helper()
	return newEnvConfig(t, func(c *Config) { c.StatsRead, c.CacheLoss = statsFixture(), f })
}

// TestStatsCacheLossSF47: see SCENARIOS SF-47. GET /api/v1/stats/cache-loss sums the runs that outlived the cache TTL
// over the range, narrowed to a project when one is asked for.
func TestStatsCacheLossSF47(t *testing.T) {
	usd := 1.5
	f := &fakeCacheLoss{rows: []model.CacheLoss{
		{RunID: "a-1", Project: projAlpha, Waits: 2, Lost: 1, LostKinds: []model.CacheWaitKind{model.WaitOwner}, USD: &usd, WaitSeconds: 700},
		{RunID: "b-1", Project: projBeta, Waits: 1, Lost: 1, LostKinds: []model.CacheWaitKind{model.WaitCI}, WaitSeconds: 900},
	}}
	e := cacheLossEnv(t, f)
	var all wire.StatsCacheLoss
	if r := statsGet(t, e, "cache-loss", url.Values{"range": {"7d"}}, &all); r.StatusCode != http.StatusOK {
		t.Fatalf("GET = %d %s", r.StatusCode, r.Body)
	}
	want := wire.StatsCacheLoss{Range: "7d", From: all.From, To: all.To, RunsWithWaits: 2, RunsLost: 2, Waits: 3, Lost: 2,
		WaitSeconds: 1600, ByKind: map[string]int{string(model.WaitOwner): 1, string(model.WaitCI): 1}, USDEq: 1.5, Unpriced: 1}
	if diff := cmp.Diff(want, all); diff != "" {
		t.Errorf("answer (-want +got):\n%s", diff)
	}
	if !f.win[1].Equal(all.To) || !f.win[0].Equal(all.From) {
		t.Errorf("reader window = %v; want the answer's %v..%v", f.win, all.From, all.To)
	}
	var one wire.StatsCacheLoss
	statsGet(t, e, "cache-loss", url.Values{"range": {"7d"}, paramProject: {projAlpha}}, &one)
	if one.RunsWithWaits != 1 || one.Project != projAlpha || one.Unpriced != 0 {
		t.Errorf("project answer = %+v; want only alpha's run", one)
	}
}

// TestStatsCacheLossFailSF47: see SCENARIOS SF-47. An unreadable store is a 500 and a missing reader a 500, never zeros.
func TestStatsCacheLossFailSF47(t *testing.T) {
	e := cacheLossEnv(t, &fakeCacheLoss{err: context.DeadlineExceeded})
	if r := statsGet(t, e, "cache-loss", url.Values{}, nil); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("GET on a failing store = %d; want 500", r.StatusCode)
	}
	e = newEnvConfig(t, func(c *Config) { c.StatsRead = statsFixture() })
	if r := statsGet(t, e, "cache-loss", url.Values{}, nil); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("GET without the reader = %d; want 500", r.StatusCode)
	}
}
