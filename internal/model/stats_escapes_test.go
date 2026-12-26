package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// escapeData: three escapes of alpha and one of beta in the last 24 hours, an older one, and two merges of alpha.
func escapeData() Data {
	return Data{
		Tasks: []TaskFacts{mergedAt("m1", projA, ago(time.Hour)), mergedAt("m2", projA, ago(2*time.Hour))},
		Escapes: []EscapeRow{
			{TaskID: "f1", Project: projA, FoundBy: FoundByCIMain, At: ago(time.Hour)},
			{TaskID: "f2", Project: projA, FoundBy: FoundByCIMain, At: ago(2 * time.Hour)},
			{TaskID: "f3", Project: projA, FoundBy: FoundByReviewFollowUp, At: ago(3 * time.Hour)},
			{TaskID: "f4", Project: projB, FoundBy: FoundByProduction, At: ago(30 * time.Minute)},
			{TaskID: "f0", Project: projB, FoundBy: FoundByOwner, At: ago(3 * Day)},
		},
	}
}

// TestEscapedDefectsSF104: see SCENARIOS SF-104. escaped_defects counts the tasks with a found_by created in the
// window, by found_by and by project, and lists them.
func TestEscapedDefectsSF104(t *testing.T) {
	w := Range24h.Window(queryNow).Whole()
	d := escapeData()
	if v := Compute(MeasureEscapedDefects, d, w); f64(v.Value) != "4" || v.Samples != 4 {
		t.Errorf("Compute = %s over %d samples; want 4 over 4", f64(v.Value), v.Samples)
	}
	if v := Compute(MeasureEscapedDefects, Data{}, w); f64(v.Value) != "0" {
		t.Errorf("Compute without rows = %s; want 0", f64(v.Value))
	}
	for _, tc := range []struct {
		by   Dimension
		d    Data
		want map[string]string
	}{
		{DimFoundBy, d, map[string]string{string(FoundByCIMain): "2", string(FoundByReviewFollowUp): "1",
			string(FoundByProduction): "1"}},
		{DimFoundBy, d.ForProjects([]string{projB}), map[string]string{string(FoundByProduction): "1"}},
		{DimProject, d, map[string]string{projA: "3", projB: "1"}},
	} {
		got := map[string]string{}
		for _, g := range Breakdown(MeasureEscapedDefects, tc.by, tc.d, w) {
			got[g.Key] = f64(g.Value.Value)
		}
		if diff := cmp.Diff(tc.want, got); diff != "" {
			t.Errorf("by %s (-want +got):\n%s", tc.by, diff)
		}
	}
	tasks, err := Drill(MeasureEscapedDefects, d, w)
	if err != nil || len(tasks) != 4 || tasks[0].TaskID != "f1" {
		t.Errorf("Drill = %+v, %v; want f1 first of 4 tasks", tasks, err)
	}
	if _, err := ParseDimension(MeasureEscapedDefects, string(DimFoundBy)); err != nil {
		t.Errorf("ParseDimension(found_by) = %v", err)
	}
	if _, err := ParseDimension(MeasureMerged, string(DimFoundBy)); !errors.Is(err, ErrUnknownDimension) {
		t.Errorf("ParseDimension(merged, found_by) = %v; want ErrUnknownDimension", err)
	}
	if !MeasureEscapedDefects.LowerIsBetter() || MeasureEscapedDefects.Unit() != UnitCount {
		t.Errorf("escaped_defects: lower is better %v, unit %s; want true, count",
			MeasureEscapedDefects.LowerIsBetter(), MeasureEscapedDefects.Unit())
	}
	if got := d.Window(ago(90*time.Minute), queryNow).Escapes; len(got) != 2 {
		t.Errorf("Window escapes = %+v; want f1 and f4", got)
	}
}

// TestEscapesPer100SF105: see SCENARIOS SF-105. escapes_per_100_merges is the escapes times 100 over the merges of
// the window and empty without a merge.
func TestEscapesPer100SF105(t *testing.T) {
	w := Range24h.Window(queryNow).Whole()
	d := escapeData()
	if v := Compute(MeasureEscapesPer100, d, w); f64(v.Value) != "200" || v.Samples != 2 {
		t.Errorf("Compute = %s over %d samples; want 200 over the 2 merges", f64(v.Value), v.Samples)
	}
	t.Run("SF-105_escapes_per_100_merges_is_empty_in_a_window_without_a_merge", func(t *testing.T) {
		noMerge := Data{Escapes: d.Escapes}
		if v := Compute(MeasureEscapesPer100, noMerge, w); v.Value != nil || v.Samples != 0 {
			t.Errorf("Compute = %s over %d samples; want empty, not zero", f64(v.Value), v.Samples)
		}
		if v := Compute(MeasureEscapedDefects, noMerge, w); f64(v.Value) != "4" {
			t.Errorf("escaped_defects of the same window = %s; want 4", f64(v.Value))
		}
	})
	got := map[string]string{}
	for _, g := range Breakdown(MeasureEscapesPer100, DimProject, d, w) {
		got[g.Key] = f64(g.Value.Value)
	}
	if diff := cmp.Diff(map[string]string{projA: "150", projB: noValue}, got); diff != "" {
		t.Errorf("by project (-want +got):\n%s", diff)
	}
	if _, err := Drill(MeasureEscapesPer100, d, w); !errors.Is(err, ErrNoDrill) {
		t.Errorf("Drill = %v; want ErrNoDrill", err)
	}
	if !MeasureEscapesPer100.LowerIsBetter() || MeasureEscapesPer100.Unit() != UnitCount {
		t.Errorf("escapes_per_100_merges: lower is better %v, unit %s; want true, count",
			MeasureEscapesPer100.LowerIsBetter(), MeasureEscapesPer100.Unit())
	}
}

// TestParseFoundBySF101: see SCENARIOS SF-101. Every value and empty parse; another names the six.
func TestParseFoundBySF101(t *testing.T) {
	for _, v := range append([]FoundBy{""}, AllFoundBy...) {
		if got, err := ParseFoundBy(string(v)); err != nil || got != v {
			t.Errorf("ParseFoundBy(%q) = %q, %v", v, got, err)
		}
	}
	_, err := ParseFoundBy("qa")
	if !errors.Is(err, ErrUnknownValue) || len(AllFoundBy) != 6 {
		t.Fatalf("ParseFoundBy(qa) = %v over %d values; want ErrUnknownValue over six", err, len(AllFoundBy))
	}
	for _, v := range AllFoundBy {
		if !strings.Contains(err.Error(), string(v)) {
			t.Errorf("err %q does not name %s", err, v)
		}
	}
}
