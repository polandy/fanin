package stats

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func arbiterData() Data {
	row := func(p string, o ArbiterOutcome, ago time.Duration) ArbiterRow {
		return ArbiterRow{TaskID: "t", Project: p, Outcome: o, At: queryNow.Add(-ago)}
	}
	return Data{Arbiter: []ArbiterRow{
		row(projA, ArbiterRaised, 5*time.Hour), row(projA, ArbiterRaised, 4*time.Hour), row(projA, ArbiterRaised, 3*time.Hour),
		row(projA, ArbiterAgreed, 2*time.Hour), row(projA, ArbiterDiffered, time.Hour), row(projA, ArbiterAgreed, 50*time.Minute),
		row(projB, ArbiterRaised, 4*time.Hour), row(projB, ArbiterDiffered, 3*time.Hour),
		row(projB, ArbiterRaised, 3*Day),
	}}
}

// TestArbiterAgreementOC43: see SCENARIOS OC-43. Rulings, answered, agreed and the agreement ratio per project.
func TestArbiterAgreementOC43(t *testing.T) {
	w := Range24h.Window(queryNow).Whole()
	d := arbiterData()
	for m, want := range map[Measure]map[string]string{
		MeasureArbiterRulings:   {projA: "3", projB: "1"},
		MeasureArbiterAnswered:  {projA: "3", projB: "1"},
		MeasureArbiterAgreed:    {projA: "2", projB: "0"},
		MeasureArbiterAgreement: {projA: "0.6666666666666666", projB: "0"},
	} {
		t.Run("OC-43_"+string(m), func(t *testing.T) {
			got := map[string]string{}
			for _, g := range Breakdown(m, DimProject, d, w) {
				got[g.Key] = f64(g.Value.Value)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("by project (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("OC-43_no_answer_has_no_percent", func(t *testing.T) {
		v := Compute(MeasureArbiterAgreement, Data{Arbiter: d.Arbiter[:1]}, w)
		if v.Value != nil || v.Samples != 0 {
			t.Errorf("agreement without an answer = %s over %d samples; want none", f64(v.Value), v.Samples)
		}
		if v := Compute(MeasureArbiterRulings, Data{}, w); f64(v.Value) != "0" {
			t.Errorf("rulings without rows = %s; want 0", f64(v.Value))
		}
	})
	t.Run("OC-43_unit", func(t *testing.T) {
		if MeasureArbiterAgreement.Unit() != UnitRatio || MeasureArbiterRulings.Unit() != UnitCount {
			t.Errorf("units %s, %s; want ratio, count", MeasureArbiterAgreement.Unit(), MeasureArbiterRulings.Unit())
		}
	})
}
