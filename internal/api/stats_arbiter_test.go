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

// TestStatsArbiterAgreementOC44: see SCENARIOS OC-44. The breakdown answers the four arbiter measures per project.
func TestStatsArbiterAgreementOC44(t *testing.T) {
	f := statsFixture()
	row := func(p string, o model.ArbiterOutcome) model.ArbiterRow {
		return model.ArbiterRow{TaskID: "a", Project: p, Outcome: o, At: t0.Add(-10 * time.Minute)}
	}
	f.data.Arbiter = []model.ArbiterRow{
		row(projAlpha, model.ArbiterRaised), row(projAlpha, model.ArbiterRaised), row(projAlpha, model.ArbiterAgreed),
		row(projAlpha, model.ArbiterDiffered), row(projBeta, model.ArbiterRaised),
	}
	for m, want := range map[model.Measure]map[string]any{
		model.MeasureArbiterRulings:   {projAlpha: 2.0, projBeta: 1.0},
		model.MeasureArbiterAnswered:  {projAlpha: 2.0, projBeta: 0.0},
		model.MeasureArbiterAgreed:    {projAlpha: 1.0, projBeta: 0.0},
		model.MeasureArbiterAgreement: {projAlpha: 0.5, projBeta: nil},
	} {
		t.Run("OC-44_"+string(m), func(t *testing.T) {
			q := url.Values{paramMetric: {string(m)}, paramBy: {paramProject}, paramRange: {string(model.Range1h)}}
			var got wire.StatsBreakdown
			if resp := statsGet(t, statsEnv(t, f), routeBreakdown, q, &got); resp.StatusCode != http.StatusOK {
				t.Fatalf("breakdown = %d %s", resp.StatusCode, resp.Body)
			}
			keys := map[string]any{}
			for _, g := range got.Groups {
				keys[g.Key] = num(g.Value)
			}
			if d := cmp.Diff(want, keys); d != "" {
				t.Errorf("%s by project (-want +got):\n%s", m, d)
			}
		})
	}
	t.Run("OC-44_summary", func(t *testing.T) {
		q := url.Values{paramRange: {string(model.Range1h)}}
		var got wire.StatsSummary
		if resp := statsGet(t, statsEnv(t, f), routeSummary, q, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("summary = %d %s", resp.StatusCode, resp.Body)
		}
		if v := num(metricOf(t, got, model.MeasureArbiterAgreement).Value); v != 0.5 {
			t.Errorf("summary arbiter_agreement = %v, want 0.5", v)
		}
	})
}
