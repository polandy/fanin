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

// TestStatsOwnerInterventionsOA52: see SCENARIOS OA-52. The breakdown answers owner_interventions per project and
// per kind; a project filter narrows it.
func TestStatsOwnerInterventionsOA52(t *testing.T) {
	f := statsFixture()
	f.data.Interventions = []model.InterventionRow{
		{TaskID: "a", Project: projAlpha, Kind: model.InterventionTaskResume, At: t0.Add(-20 * time.Minute)},
		{TaskID: "a", Project: projAlpha, Kind: model.InterventionTaskExpedite, At: t0.Add(-10 * time.Minute)},
		{TaskID: "b", Project: projBeta, Kind: model.InterventionTaskResume, At: t0.Add(-5 * time.Minute)},
	}
	for _, tc := range []struct {
		by, project string
		want        map[string]any
	}{
		{paramProject, "", map[string]any{projAlpha: 2.0, projBeta: 1.0}},
		{byKind, "", map[string]any{model.InterventionTaskResume: 2.0, model.InterventionTaskExpedite: 1.0}},
		{byKind, projAlpha, map[string]any{model.InterventionTaskResume: 1.0, model.InterventionTaskExpedite: 1.0}},
	} {
		t.Run("OA-52_by_"+tc.by+"_"+tc.project, func(t *testing.T) {
			q := url.Values{paramMetric: {string(model.MeasureOwnerInterventions)}, paramBy: {tc.by},
				paramRange: {string(model.Range1h)}}
			if tc.project != "" {
				q.Set(paramProject, tc.project)
			}
			var got wire.StatsBreakdown
			if resp := statsGet(t, statsEnv(t, f), routeBreakdown, q, &got); resp.StatusCode != http.StatusOK {
				t.Fatalf("breakdown = %d %s", resp.StatusCode, resp.Body)
			}
			keys := map[string]any{}
			for _, g := range got.Groups {
				keys[g.Key] = num(g.Value)
			}
			if d := cmp.Diff(tc.want, keys); d != "" {
				t.Errorf("owner_interventions by %s (-want +got):\n%s", tc.by, d)
			}
		})
	}
}

// TestStatsRedCausesRC6: see SCENARIOS RC-6. The breakdown answers red_causes per project and per cause key.
func TestStatsRedCausesRC6(t *testing.T) {
	f := statsFixture()
	f.data.RedCauses = []model.RedCauseRow{
		{TaskID: "a", Project: projAlpha, Cause: model.RedLint, At: t0.Add(-20 * time.Minute)},
		{TaskID: "a", Project: projAlpha, Cause: model.RedInfra, At: t0.Add(-10 * time.Minute)},
		{TaskID: "b", Project: projBeta, Cause: model.RedLint, At: t0.Add(-5 * time.Minute)},
	}
	for _, tc := range []struct {
		by   string
		want map[string]any
	}{
		{paramProject, map[string]any{projAlpha: 2.0, projBeta: 1.0}},
		{byKind, map[string]any{string(model.RedLint): 2.0, string(model.RedInfra): 1.0}},
	} {
		t.Run("RC-6_by_"+tc.by, func(t *testing.T) {
			q := url.Values{paramMetric: {string(model.MeasureRedCauses)}, paramBy: {tc.by},
				paramRange: {string(model.Range1h)}}
			var got wire.StatsBreakdown
			if resp := statsGet(t, statsEnv(t, f), routeBreakdown, q, &got); resp.StatusCode != http.StatusOK {
				t.Fatalf("breakdown = %d %s", resp.StatusCode, resp.Body)
			}
			keys := map[string]any{}
			for _, g := range got.Groups {
				keys[g.Key] = num(g.Value)
			}
			if d := cmp.Diff(tc.want, keys); d != "" {
				t.Errorf("red_causes by %s (-want +got):\n%s", tc.by, d)
			}
		})
	}
}

// byKind is the breakdown dimension name used in the stats route tests.
const byKind = "kind"
