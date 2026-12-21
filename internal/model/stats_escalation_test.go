package model

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// TestModelEscalationsMC12 covers SCENARIOS MC-12: model_escalations counts the escalations in the window, by kind
// per ladder level reached, and drills to the tasks behind them.
func TestModelEscalationsMC12(t *testing.T) {
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	w := Window{From: t0.Add(-time.Hour), To: t0}
	d := Data{Escalations: []EscalationRow{
		{TaskID: "a", Project: "p", Level: "1", At: t0.Add(-50 * time.Minute)},
		{TaskID: "a", Project: "p", Level: "2", At: t0.Add(-40 * time.Minute)},
		{TaskID: "b", Project: "q", Level: "1", At: t0.Add(-30 * time.Minute)},
		{TaskID: "c", Project: "p", Level: "1", At: t0.Add(-2 * time.Hour)},
	}}
	if v := Compute(MeasureModelEscalations, d, w.Whole()); v.Value == nil || *v.Value != 3 || v.Samples != 3 {
		t.Errorf("Compute = %+v, want 3 escalations", v)
	}
	if v := Compute(MeasureModelEscalations, Data{}, w.Whole()); v.Value == nil || *v.Value != 0 {
		t.Errorf("Compute of none = %+v, want a count of 0", v)
	}
	if _, err := ParseDimension(MeasureModelEscalations, string(DimKind)); err != nil {
		t.Errorf("ParseDimension(kind) = %v, want accepted", err)
	}
	count := func(gs []Group) map[string]float64 {
		out := map[string]float64{}
		for _, g := range gs {
			out[g.Key] = *g.Value.Value
		}
		return out
	}
	byLevel := count(Breakdown(MeasureModelEscalations, DimKind, d, w.Whole()))
	if diff := cmp.Diff(map[string]float64{"1": 2, "2": 1}, byLevel); diff != "" {
		t.Errorf("by level (-want +got):\n%s", diff)
	}
	byProject := count(Breakdown(MeasureModelEscalations, DimProject, d.ForProjects([]string{"p"}), w.Whole()))
	if diff := cmp.Diff(map[string]float64{"p": 2}, byProject); diff != "" {
		t.Errorf("by project (-want +got):\n%s", diff)
	}
	if got := d.Window(w.From, w.To).Escalations; len(got) != 3 {
		t.Errorf("window rows = %d, want 3", len(got))
	}
	drill, err := Drill(MeasureModelEscalations, d, w.Whole())
	if err != nil || len(drill) != 2 || drill[0].TaskID != "a" || drill[0].Samples != 2 {
		t.Errorf("Drill = %+v, %v; want a with 2, then b", drill, err)
	}
	if !MeasureModelEscalations.LowerIsBetter() || MeasureModelEscalations.Unit() != UnitCount {
		t.Error("model_escalations is a count where lower is better")
	}
}
