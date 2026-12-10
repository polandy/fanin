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

// TestStatsTokenUseSF44: see SCENARIOS SF-44. The route sums the merged tasks per project and model and lists the
// sonnet candidates by the default threshold.
func TestStatsTokenUseSF44(t *testing.T) {
	f := statsFixture()
	f.data.Tasks = []model.TaskFacts{
		{TaskID: "a", Project: projAlpha, Outcome: model.OutcomeMerged, FinishedAt: t0.Add(-30 * time.Minute), Model: "claude-opus-5-5",
			BillableTokens: 400, DiffLines: 20},
		{TaskID: "b", Project: projAlpha, Outcome: model.OutcomeMerged, FinishedAt: t0.Add(-20 * time.Minute), Model: "claude-sonnet-5-5",
			BillableTokens: 100, DiffLines: 20},
		{TaskID: "c", Project: projAlpha, Outcome: model.OutcomeMerged, FinishedAt: t0.Add(-10 * time.Minute),
			DiffLines: model.DiffUnknown},
	}
	e := statsEnv(t, f)
	var got wire.StatsTokenUse
	if resp := statsGet(t, e, "token-use", url.Values{paramRange: {"1h"}}, &got); resp.StatusCode != http.StatusOK {
		t.Fatalf("token-use = %d %s", resp.StatusCode, resp.Body)
	}
	p := func(v float64) *float64 { return &v }
	want := wire.StatsTokenUse{
		All:      wire.StatsTokenGroup{Merged: 3, WithTokens: 2, Total: 500, P50: p(100), P90: p(400)},
		Projects: []wire.StatsTokenGroup{{Key: projAlpha, Merged: 3, WithTokens: 2, Total: 500, P50: p(100), P90: p(400)}},
		Models: []wire.StatsTokenGroup{{Key: "claude-opus-5-5", Merged: 1, WithTokens: 1, Total: 400, P50: p(400), P90: p(400)},
			{Key: "claude-sonnet-5-5", Merged: 1, WithTokens: 1, Total: 100, P50: p(100), P90: p(100)},
			{Key: model.ModelUnknown, Merged: 1}},
		SonnetMaxDiffLines: model.DefaultSonnetMaxDiffLines,
		Candidates:         []wire.StatsSonnetCandidate{{TaskID: "a", Project: projAlpha, Model: "claude-opus-5-5", DiffLines: 20, Tokens: 400}},
	}
	got.Range, got.From, got.To, got.Project = "", time.Time{}, time.Time{}, ""
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("token use (-want +got):\n%s", diff)
	}
	t.Run("SF-44_bad_range_is_a_400", func(t *testing.T) {
		if resp := statsGet(t, e, "token-use", url.Values{paramRange: {"yesterday"}}, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", resp.StatusCode)
		}
	})
}
