package stats

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

func interventionData() Data {
	return Data{Interventions: []InterventionRow{
		{TaskID: "a1", Project: projA, Kind: model.InterventionTaskResume, At: ago(time.Hour)},
		{TaskID: "a1", Project: projA, Kind: model.InterventionTaskResume, At: ago(2 * time.Hour)},
		{TaskID: "a2", Project: projA, Kind: model.InterventionHoldAdd, At: ago(90 * time.Minute)},
		{TaskID: "b1", Project: projB, Kind: model.InterventionTaskResume, At: ago(30 * time.Minute)},
		{TaskID: "b1", Project: projB, Kind: model.InterventionTaskExpedite, At: ago(20 * time.Minute)},
		{TaskID: "old", Project: projB, Kind: model.InterventionHoldLift, At: ago(3 * Day)},
	}}
}

// TestOwnerInterventionsOA52: see SCENARIOS OA-52. The count per project and per kind inside the window, and the
// tasks behind it.
func TestOwnerInterventionsOA52(t *testing.T) {
	w := Range24h.Window(queryNow).Whole()
	d := interventionData()
	if v := Compute(MeasureOwnerInterventions, d, w); f64(v.Value) != "5" || v.Samples != 5 {
		t.Errorf("Compute = %s over %d samples; want 5 over 5", f64(v.Value), v.Samples)
	}
	if v := Compute(MeasureOwnerInterventions, Data{}, w); f64(v.Value) != "0" || v.Samples != 0 {
		t.Errorf("Compute without rows = %s over %d samples; want 0 over 0", f64(v.Value), v.Samples)
	}
	got := map[string]string{}
	for _, g := range Breakdown(MeasureOwnerInterventions, DimProject, d, w) {
		got[g.Key] = f64(g.Value.Value)
	}
	if diff := cmp.Diff(map[string]string{projA: "3", projB: "2"}, got); diff != "" {
		t.Errorf("by project (-want +got):\n%s", diff)
	}
	got = map[string]string{}
	for _, g := range Breakdown(MeasureOwnerInterventions, DimKind, d, w) {
		got[g.Key] = f64(g.Value.Value)
	}
	want := map[string]string{model.InterventionTaskResume: "3", model.InterventionHoldAdd: "1",
		model.InterventionTaskExpedite: "1"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("by kind (-want +got):\n%s", diff)
	}
	tasks, err := Drill(MeasureOwnerInterventions, d, w)
	if err != nil || len(tasks) != 3 || tasks[0].TaskID != "a1" || f64(tasks[0].Value.Value) != "2" {
		t.Errorf("Drill = %+v, %v; want a1 (2) first of 3 tasks", tasks, err)
	}
	if _, err := ParseDimension(MeasureOwnerInterventions, "kind"); err != nil {
		t.Errorf("ParseDimension(kind) = %v", err)
	}
	if _, err := ParseDimension(MeasureOwnerInterventions, "host"); !errors.Is(err, ErrUnknownDimension) {
		t.Errorf("ParseDimension(host) = %v; want ErrUnknownDimension", err)
	}
}
