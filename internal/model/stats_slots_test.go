package model

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var slotT0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func slotAt(min int) time.Time { return slotT0.Add(time.Duration(min) * time.Minute) }

// TestSlotHours covers SCENARIOS SF-10.
func TestSlotHours(t *testing.T) {
	const hour = 3600
	tests := []struct {
		name    string
		changes []CapacityChange
		runs    []RunSpan
		to      time.Time
		want    []SlotHour
	}{
		{"SF-10_run_over_the_hour_boundary",
			[]CapacityChange{{Host: "h1", At: slotAt(0), Slots: 2, Reachable: true}},
			[]RunSpan{{Host: "h1", Start: slotAt(30), End: slotAt(90)}},
			slotAt(120),
			[]SlotHour{
				{Hour: slotAt(0), Host: "h1", Busy: 1800, Available: 2 * hour},
				{Hour: slotAt(60), Host: "h1", Busy: 1800, Available: 2 * hour},
			}},
		{"SF-10_capacity_change_mid_hour",
			[]CapacityChange{{Host: "h1", At: slotAt(0), Slots: 2, Reachable: true}, {Host: "h1", At: slotAt(30), Slots: 4, Reachable: true}},
			nil, slotAt(60),
			[]SlotHour{{Hour: slotAt(0), Host: "h1", Available: 1800*2 + 1800*4}}},
		{"SF-10_unreachable_counts_as_available_and_is_kept_apart",
			[]CapacityChange{{Host: "h1", At: slotAt(0), Slots: 1, Reachable: true}, {Host: "h1", At: slotAt(15), Slots: 1, Reachable: false},
				{Host: "h1", At: slotAt(45), Slots: 1, Reachable: true}},
			nil, slotAt(60),
			[]SlotHour{{Hour: slotAt(0), Host: "h1", Available: hour, Unreachable: 1800}}},
		{"SF-10_open_run_ends_at_the_horizon_and_hosts_stay_apart",
			[]CapacityChange{{Host: "h1", At: slotAt(0), Slots: 1, Reachable: true}, {Host: "h2", At: slotAt(0), Slots: 3, Reachable: true}},
			[]RunSpan{{Host: "h2", Start: slotAt(20)}}, slotAt(50),
			[]SlotHour{
				{Hour: slotAt(0), Host: "h1", Available: 50 * 60},
				{Hour: slotAt(0), Host: "h2", Busy: 30 * 60, Available: 3 * 50 * 60},
			}},
		{"SF-10_capacity_before_the_window_carries_in",
			[]CapacityChange{{Host: "h1", At: slotAt(-300), Slots: 1, Reachable: true}},
			nil, slotAt(60),
			[]SlotHour{{Hour: slotAt(0), Host: "h1", Available: hour}}},
		{"SF-10_no_capacity_event_means_no_available_time",
			nil, []RunSpan{{Host: "h1", Start: slotAt(0), End: slotAt(10)}}, slotAt(60),
			[]SlotHour{{Hour: slotAt(0), Host: "h1", Busy: 600}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SlotHours(tc.changes, tc.runs, nil, slotT0, tc.to)
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("SlotHours mismatch (-want +got):\n%s", d)
			}
		})
	}
	t.Run("SF-10_from_is_cut_to_the_hour_and_later_hours_are_untouched", func(t *testing.T) {
		got := SlotHours([]CapacityChange{{Host: "h1", At: slotAt(0), Slots: 1, Reachable: true}}, nil, nil, slotAt(70), slotAt(120))
		want := []SlotHour{{Hour: slotAt(60), Host: "h1", Available: hour}}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("mismatch (-want +got):\n%s", d)
		}
	})
}

// TestSlotHoursZeroFrom covers SCENARIOS SF-10: a zero from starts at the first change or run, not at year 1.
func TestSlotHoursZeroFrom(t *testing.T) {
	changes := []CapacityChange{{Host: "h1", At: slotAt(30), Slots: 1, Reachable: true}}
	runs := []RunSpan{{Host: "h1", Start: slotAt(45), End: slotAt(75)}}
	want := SlotHours(changes, runs, runs, slotAt(0), slotAt(120))
	if len(want) == 0 {
		t.Fatal("SlotHours with a bounded from = no rows, want some")
	}
	if d := cmp.Diff(want, SlotHours(changes, runs, runs, time.Time{}, slotAt(120))); d != "" {
		t.Errorf("zero from differs from the first hour (-bounded +zero):\n%s", d)
	}
	if got := SlotHours(nil, nil, nil, time.Time{}, slotAt(120)); got != nil {
		t.Errorf("SlotHours without changes or runs = %v, want nil", got)
	}
}

// TestSlotHoursHeldAndPeak covers SCENARIOS SF-32: busy time comes from the held spans, the peak from the live runs.
func TestSlotHoursHeldAndPeak(t *testing.T) {
	changes := []CapacityChange{{Host: "h1", At: slotAt(0), Slots: 2, Reachable: true}}
	// One run lives 0-60 but holds a slot only 0-10 (it gates after); a second lives 20-40 and holds it all.
	held := []RunSpan{{Host: "h1", Start: slotAt(0), End: slotAt(10)}, {Host: "h1", Start: slotAt(20), End: slotAt(40)}}
	live := []RunSpan{{Host: "h1", Start: slotAt(0), End: slotAt(60)}, {Host: "h1", Start: slotAt(20), End: slotAt(40)},
		{Host: "h1", Start: slotAt(40), End: slotAt(50)}}
	got := SlotHours(changes, held, live, slotT0, slotAt(60))
	want := []SlotHour{{Hour: slotAt(0), Host: "h1", Busy: 30 * 60, Available: 2 * 3600, Peak: 2}}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("SlotHours mismatch (-want +got):\n%s", d)
	}
}

// TestClassHours covers SCENARIOS SF-33: held slot-seconds per hour, project and class.
func TestClassHours(t *testing.T) {
	spans := []ClassSpan{
		{Project: "a", Class: ClassFresh, Start: slotAt(30), End: slotAt(90)},
		{Project: "a", Class: ClassGateReturn, Start: slotAt(0), End: slotAt(10)},
		{Project: "b", Class: ClassFresh, Start: slotAt(100)},
		{Project: "a", Class: ClassFresh, Start: slotAt(40), End: slotAt(50)},
	}
	got := ClassHours(spans, slotT0, slotAt(110))
	want := []ClassHour{
		{Hour: slotAt(0), Project: "a", Class: ClassFresh, Busy: 40 * 60},
		{Hour: slotAt(0), Project: "a", Class: ClassGateReturn, Busy: 10 * 60},
		{Hour: slotAt(60), Project: "a", Class: ClassFresh, Busy: 30 * 60},
		{Hour: slotAt(60), Project: "b", Class: ClassFresh, Busy: 10 * 60},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("ClassHours mismatch (-want +got):\n%s", d)
	}
	if got := ClassHours(nil, slotT0, slotAt(60)); got != nil {
		t.Errorf("ClassHours without spans = %v, want nil", got)
	}
}

// TestSlotMeasuresSF85 covers SCENARIOS SF-85: a run on the local host counts, and a window without runs has no data.
func TestSlotMeasuresSF85(t *testing.T) {
	to := slotAt(60)
	changes := []CapacityChange{{Host: LocalHost, At: slotAt(0), Slots: 2, Reachable: true}}
	spans := []RunSpan{{Host: LocalHost, Start: slotAt(0), End: slotAt(30)}}
	w := Window{From: slotAt(0), To: to}
	t.Run("SF-85_a_local_run_counts_in_utilisation_and_peak", func(t *testing.T) {
		d := Data{Slots: SlotHours(changes, spans, spans, slotT0, to)}
		got := []string{}
		for _, m := range []Measure{MeasureSlotUtilisation, MeasurePeakWorkers} {
			got = append(got, f64(Compute(m, d, w.Whole()).Value))
		}
		if diff := cmp.Diff([]string{"0.25", "1"}, got); diff != "" {
			t.Errorf("utilisation, peak (-want +got):\n%s", diff)
		}
	})
	t.Run("SF-85_a_window_without_runs_has_no_data", func(t *testing.T) {
		for _, m := range []Measure{MeasureSlotUtilisation, MeasurePeakWorkers} {
			if v := Compute(m, Data{}, w.Whole()); v.Value != nil || v.Samples != 0 {
				t.Errorf("%s = %s over %d samples, want no data", m, f64(v.Value), v.Samples)
			}
		}
	})
	t.Run("SF-85_facts_version_raised", func(t *testing.T) {
		if FactsVersion != 10 {
			t.Errorf("FactsVersion = %d, want 10 so that stored slot hours are recounted", FactsVersion)
		}
	})
}
