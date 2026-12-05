package stats

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var slotT0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func at(min int) time.Time { return slotT0.Add(time.Duration(min) * time.Minute) }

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
			[]CapacityChange{{Host: "h1", At: at(0), Slots: 2, Reachable: true}},
			[]RunSpan{{Host: "h1", Start: at(30), End: at(90)}},
			at(120),
			[]SlotHour{
				{Hour: at(0), Host: "h1", Busy: 1800, Available: 2 * hour},
				{Hour: at(60), Host: "h1", Busy: 1800, Available: 2 * hour},
			}},
		{"SF-10_capacity_change_mid_hour",
			[]CapacityChange{{Host: "h1", At: at(0), Slots: 2, Reachable: true}, {Host: "h1", At: at(30), Slots: 4, Reachable: true}},
			nil, at(60),
			[]SlotHour{{Hour: at(0), Host: "h1", Available: 1800*2 + 1800*4}}},
		{"SF-10_unreachable_counts_as_available_and_is_kept_apart",
			[]CapacityChange{{Host: "h1", At: at(0), Slots: 1, Reachable: true}, {Host: "h1", At: at(15), Slots: 1, Reachable: false},
				{Host: "h1", At: at(45), Slots: 1, Reachable: true}},
			nil, at(60),
			[]SlotHour{{Hour: at(0), Host: "h1", Available: hour, Unreachable: 1800}}},
		{"SF-10_open_run_ends_at_the_horizon_and_hosts_stay_apart",
			[]CapacityChange{{Host: "h1", At: at(0), Slots: 1, Reachable: true}, {Host: "h2", At: at(0), Slots: 3, Reachable: true}},
			[]RunSpan{{Host: "h2", Start: at(20)}}, at(50),
			[]SlotHour{
				{Hour: at(0), Host: "h1", Available: 50 * 60},
				{Hour: at(0), Host: "h2", Busy: 30 * 60, Available: 3 * 50 * 60},
			}},
		{"SF-10_capacity_before_the_window_carries_in",
			[]CapacityChange{{Host: "h1", At: at(-300), Slots: 1, Reachable: true}},
			nil, at(60),
			[]SlotHour{{Hour: at(0), Host: "h1", Available: hour}}},
		{"SF-10_no_capacity_event_means_no_available_time",
			nil, []RunSpan{{Host: "h1", Start: at(0), End: at(10)}}, at(60),
			[]SlotHour{{Hour: at(0), Host: "h1", Busy: 600}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SlotHours(tc.changes, tc.runs, slotT0, tc.to)
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("SlotHours mismatch (-want +got):\n%s", d)
			}
		})
	}
	t.Run("SF-10_from_is_cut_to_the_hour_and_later_hours_are_untouched", func(t *testing.T) {
		got := SlotHours([]CapacityChange{{Host: "h1", At: at(0), Slots: 1, Reachable: true}}, nil, at(70), at(120))
		want := []SlotHour{{Hour: at(60), Host: "h1", Available: hour}}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("mismatch (-want +got):\n%s", d)
		}
	})
}
