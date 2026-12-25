package hostload

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// readLoads gives the host one reading per load per core, a probe apart, and returns the states.
func (h *host) readLoads(loads ...float64) []model.HostLoadState {
	out := make([]model.HostLoadState, len(loads))
	for i, l := range loads {
		out[i] = h.read(idle(perCore(l))).State
	}
	return out
}

func states(n int, s model.HostLoadState) []model.HostLoadState {
	out := make([]model.HostLoadState, n)
	for i := range out {
		out[i] = s
	}
	return out
}

// TestLD22TheLoadFillsAHostOnlyWhenItLasts: see SCENARIOS LD-22.
func TestLD22TheLoadFillsAHostOnlyWhenItLasts(t *testing.T) {
	room, full := model.HostLoadRoom, model.HostLoadFull
	tests := []struct {
		name  string
		loads []float64
		want  []model.HostLoadState
	}{
		{"three_over_and_one_under_keep_room", []float64{1.2, 1.2, 1.2, 0.9, 1.2, 1.2, 1.2},
			states(7, room)},
		{"four_over_fill_it", []float64{1.2, 1.0, 1.2, 1.3}, []model.HostLoadState{room, room, room, full}},
		{"full_stays_until_two_at_or_under_the_lower_limit", []float64{1.2, 1.2, 1.2, 1.2, 0.9, 0.7, 0.9, 0.7, 0.6},
			[]model.HostLoadState{room, room, room, full, full, full, full, full, room}},
		{"room_again_needs_four_over_once_more", []float64{1.2, 1.2, 1.2, 1.2, 0.6, 0.6, 1.2, 1.2, 1.2, 1.2},
			[]model.HostLoadState{room, room, room, full, full, room, room, room, room, full}},
	}
	for _, tc := range tests {
		t.Run("LD-22_"+tc.name, func(t *testing.T) {
			if d := cmp.Diff(tc.want, newHost().readLoads(tc.loads...)); d != "" {
				t.Errorf("states (-want +got):\n%s", d)
			}
		})
	}
}

// TestLD22TheVerdictNamesHowLongTheLoadLasted: see SCENARIOS LD-22.
func TestLD22TheVerdictNamesHowLongTheLoadLasted(t *testing.T) {
	h := newHost()
	h.readLoads(1.375, 1.375, 1.375, 1.375)
	want := Verdict{State: model.HostLoadFull, Measure: model.HostMeasureLoad, Value: 1.375, Limit: LoadFullAt,
		Unit: UnitPerCore, Kind: LimitSoft, For: 3 * ProbeInterval}
	got := h.judge()
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("verdict after four readings (-want +got):\n%s", d)
	}
	if w, g := "load 1.4 per core for 2 min, limit 1.0", got.Words(); g != w {
		t.Errorf("words = %q, want %q", g, w)
	}
	h.readLoads(1.3125)
	if got := h.judge(); got.For != 4*ProbeInterval || got.Words() != "load 1.3 per core for 2 min, limit 1.0" {
		t.Errorf("verdict after five readings = %+v (%q), want 2 min", got, got.Words())
	}
	h.readLoads(0.9)
	if got := h.judge(); got.State != model.HostLoadFull || got.For != 0 || got.Words() != "load 0.9 per core, limit 0.7" {
		t.Errorf("verdict between the limits = %+v (%q), want full without a time", got, got.Words())
	}
}

// TestLD22ARowEndsAtAGapOrAMissingLoad: see SCENARIOS LD-22.
func TestLD22ARowEndsAtAGapOrAMissingLoad(t *testing.T) {
	t.Run("LD-22_a_gap_starts_the_row_again", func(t *testing.T) {
		h := newHost()
		h.readLoads(1.2, 1.2, 1.2)
		h.clk.Advance(StaleAfter)
		got := h.readLoads(1.2, 1.2, 1.2, 1.2)
		if d := cmp.Diff([]model.HostLoadState{model.HostLoadRoom, model.HostLoadRoom, model.HostLoadRoom,
			model.HostLoadFull}, got); d != "" {
			t.Errorf("states after the gap (-want +got):\n%s", d)
		}
	})
	t.Run("LD-22_a_reading_without_load1_starts_the_row_again", func(t *testing.T) {
		h := newHost()
		h.readLoads(1.2, 1.2, 1.2)
		if got := h.read(idle(func(r *Reading) { r.Load1 = nil })).State; got != model.HostLoadUnknown {
			t.Fatalf("state without load1 = %s, want unknown", got)
		}
		got := h.readLoads(1.2, 1.2, 1.2, 1.2)
		if d := cmp.Diff([]model.HostLoadState{model.HostLoadRoom, model.HostLoadRoom, model.HostLoadRoom,
			model.HostLoadFull}, got); d != "" {
			t.Errorf("states after the missing load1 (-want +got):\n%s", d)
		}
	})
	t.Run("LD-22_neither_clears_a_full_host", func(t *testing.T) {
		h := newHost()
		h.readLoads(1.2, 1.2, 1.2, 1.2)
		h.read(idle(func(r *Reading) { r.Load1 = nil }))
		h.clk.Advance(StaleAfter)
		if got := h.readLoads(0.6); got[0] != model.HostLoadFull {
			t.Errorf("state after a missing load1 and a gap = %s, want full", got[0])
		}
	})
}

// TestLD22AHardLimitNeedsOneReading: see SCENARIOS LD-22.
func TestLD22AHardLimitNeedsOneReading(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reading Reading
		measure model.HostMeasure
	}{
		{"disk", idle(disk(5, 200)), model.HostMeasureDisk},
		{"memory_below_5_percent", idle(memory(4, 100)), model.HostMeasureMemory},
		{"pressure_critical", idle(mac(PressureCritical)), model.HostMeasureMemory},
	} {
		t.Run("LD-22_"+tc.name, func(t *testing.T) {
			v := newHost().read(tc.reading)
			if v.State != model.HostLoadFull || v.Kind != LimitHard || v.Measure != tc.measure {
				t.Errorf("verdict after one reading = %+v, want full by a hard %s limit", v, tc.measure)
			}
		})
	}
}

// TestLD23TheChargeOnTheNewestReadingHoldsAStart: see SCENARIOS LD-23.
func TestLD23TheChargeOnTheNewestReadingHoldsAStart(t *testing.T) {
	h := newHost()
	h.readLoads(1.2, 1.2, 1.2)
	if got := h.judge(); got.State != model.HostLoadRoom {
		t.Fatalf("state = %+v, want room after three readings over the limit", got)
	}
	a := h.start(ClassOrdinary)
	want := Verdict{State: model.HostLoadFull, Measure: model.HostMeasureLoad, Value: (1.2*testCores + ChargeCores) / testCores,
		Limit: LoadFullAt, Unit: UnitPerCore, Kind: LimitSoft}
	if d := cmp.Diff(Answer{Verdict: want}, a); d != "" {
		t.Errorf("answer on a host with room (-want +got):\n%s", d)
	}
	h.readLoads(0.9)
	if a := h.start(ClassOrdinary); a.Start || a.Verdict.For != time.Duration(0) {
		t.Errorf("answer at 0.9 per core = %+v, want held without a time: one more start charges it to 1.025", a)
	}
}

// TestLD22TheTimeFollowsTheOneTimeFormat: see SCENARIOS LD-22.
func TestLD22TheTimeFollowsTheOneTimeFormat(t *testing.T) {
	for _, tc := range []struct {
		name string
		For  time.Duration
		want string
	}{
		{"none", 0, ""},
		{"under a minute", 20 * time.Second, " for 1 min"},
		{"four readings", 90 * time.Second, " for 2 min"},
		{"minutes", 31*time.Minute + 30*time.Second, " for 32 min"},
		{"an hour", time.Hour, " for 1 h"},
		{"hours and minutes", 90 * time.Minute, " for 1 h 30 min"},
		{"under two days", 47 * time.Hour, " for 47 h"},
		{"days", 48 * time.Hour, " for 2 d"},
		{"days and hours", 75 * time.Hour, " for 3 d 3 h"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Verdict{For: tc.For}).Lasted(); got != tc.want {
				t.Errorf("Lasted() for %v = %q, want %q", tc.For, got, tc.want)
			}
		})
	}
}
