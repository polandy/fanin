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

const (
	costOpus     = "claude-opus-5-5"
	costSonnet   = "claude-sonnet-5-5"
	costOpenTask = "open"
)

// TestStatsTokenCostSF50: see SCENARIOS SF-50. GET /api/v1/stats/token-cost sums the merged tasks' tokens per project
// and model, leaves a task without token data out of the figures and flags the small opus merge.
func TestStatsTokenCostSF50(t *testing.T) {
	in := t0.Add(-time.Hour)
	f := &fakeStatsReader{data: model.Data{Tasks: []model.TaskFacts{
		{TaskID: "small", Project: projAlpha, Outcome: model.OutcomeMerged, FinishedAt: in, BillableTokens: 300,
			ModelTokens: map[string]int64{costOpus: 200, costSonnet: 100}, DiffLines: 30},
		{TaskID: "big", Project: projAlpha, Outcome: model.OutcomeMerged, FinishedAt: in, BillableTokens: 700,
			ModelTokens: map[string]int64{costOpus: 700}, DiffLines: 900},
		{TaskID: "bare", Project: projBeta, Outcome: model.OutcomeMerged, FinishedAt: in, DiffLines: model.DiffLinesUnknown},
		{TaskID: costOpenTask, Project: projBeta, FinishedAt: in, BillableTokens: 9, ModelTokens: map[string]int64{costOpus: 9}},
	}}}
	e := statsEnv(t, f)
	var got wire.StatsTokenCost
	if r := statsGet(t, e, "token-cost", url.Values{paramRange: {"7d"}}, &got); r.StatusCode != http.StatusOK {
		t.Fatalf("GET = %d %s", r.StatusCode, r.Body)
	}
	want := wire.StatsTokenCost{Range: "7d", From: got.From, To: got.To, Projects: []string{}, TZ: "UTC",
		Overall: wire.StatsTokenStat{PRs: 2, Total: 1000, Median: 300, P90: 700}, NoTokens: 1,
		ByProject: []wire.StatsTokenGroup{{Key: projAlpha, PRs: 2, Total: 1000, Median: 300, P90: 700}},
		ByModel: []wire.StatsTokenGroup{{Key: costOpus, PRs: 2, Total: 900, Median: 200, P90: 700},
			{Key: costSonnet, PRs: 1, Total: 100, Median: 100, P90: 100}},
		SonnetMaxDiffLines: model.DefaultSonnetMaxDiffLines,
		Candidates:         []wire.StatsSonnetCandidate{{TaskID: "small", Project: projAlpha, Model: costOpus, Tokens: 300, DiffLines: 30}}}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("answer (-want +got):\n%s", d)
	}
	var view wire.StatsView
	statsGet(t, e, "view", url.Values{paramRange: {"7d"}}, &view)
	if d := cmp.Diff(got, view.TokenCost); d != "" {
		t.Errorf("the view's token cost differs from its own route (-route +view):\n%s", d)
	}
	var none wire.StatsTokenCost
	statsGet(t, e, "token-cost", url.Values{paramRange: {"7d"}, paramProject: {projGamma}}, &none)
	if none.Overall.PRs != 0 || len(none.ByProject) != 0 || none.Candidates == nil || none.ByModel == nil {
		t.Errorf("an empty project answer = %+v; want no figures and empty lists, not null", none)
	}
}

// TestStatsTokenCostFailSF50: see SCENARIOS SF-50. An unreadable store is a 500, a bad range a 400, never zeros.
func TestStatsTokenCostFailSF50(t *testing.T) {
	e := statsEnv(t, &fakeStatsReader{err: http.ErrAbortHandler})
	if r := statsGet(t, e, "token-cost", url.Values{}, nil); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("GET on a failing store = %d; want 500", r.StatusCode)
	}
	if r := statsGet(t, statsEnv(t, statsFixture()), "token-cost", url.Values{paramRange: {"9d"}}, nil); r.StatusCode != http.StatusBadRequest {
		t.Errorf("GET with a bad range = %d; want 400", r.StatusCode)
	}
}
