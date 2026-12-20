package model

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// TestRedCausesRC6: see SCENARIOS RC-6. red_causes counts the red verdicts in the window per project and per cause,
// infra included, and lists the tasks behind it.
func TestRedCausesRC6(t *testing.T) {
	w := Range24h.Window(queryNow).Whole()
	d := Data{RedCauses: []RedCauseRow{
		{TaskID: "a1", Project: projA, Cause: RedLint, At: ago(time.Hour)},
		{TaskID: "a1", Project: projA, Cause: RedLint, At: ago(2 * time.Hour)},
		{TaskID: "a2", Project: projA, Cause: RedInfra, At: ago(90 * time.Minute)},
		{TaskID: "b1", Project: projB, Cause: RedCoverage, At: ago(30 * time.Minute)},
		{TaskID: "old", Project: projB, Cause: RedLint, At: ago(3 * Day)},
	}}
	if v := Compute(MeasureRedCauses, d, w); f64(v.Value) != "4" || v.Samples != 4 {
		t.Errorf("Compute = %s over %d samples; want 4 over 4", f64(v.Value), v.Samples)
	}
	if v := Compute(MeasureRedCauses, Data{}, w); f64(v.Value) != "0" {
		t.Errorf("Compute without rows = %s; want 0", f64(v.Value))
	}
	for _, tc := range []struct {
		by   Dimension
		d    Data
		want map[string]string
	}{
		{DimProject, d, map[string]string{projA: "3", projB: "1"}},
		{DimKind, d, map[string]string{string(RedLint): "2", string(RedInfra): "1", string(RedCoverage): "1"}},
		{DimKind, d.ForProjects([]string{projA}), map[string]string{string(RedLint): "2", string(RedInfra): "1"}},
	} {
		got := map[string]string{}
		for _, g := range Breakdown(MeasureRedCauses, tc.by, tc.d, w) {
			got[g.Key] = f64(g.Value.Value)
		}
		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Errorf("by %s (-want +got):\n%s", tc.by, diff)
		}
	}
	tasks, err := Drill(MeasureRedCauses, d, w)
	if err != nil || len(tasks) != 3 || tasks[0].TaskID != "a1" || f64(tasks[0].Value.Value) != "2" {
		t.Errorf("Drill = %+v, %v; want a1 (2) first of 3 tasks", tasks, err)
	}
	if _, err := ParseDimension(MeasureRedCauses, "kind"); err != nil {
		t.Errorf("ParseDimension(kind) = %v", err)
	}
	if !MeasureRedCauses.LowerIsBetter() || MeasureRedCauses.Unit() != UnitCount {
		t.Errorf("red_causes: lower is better %v, unit %s; want true, count", MeasureRedCauses.LowerIsBetter(),
			MeasureRedCauses.Unit())
	}
}
