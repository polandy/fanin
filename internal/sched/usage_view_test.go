package sched

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/quota"
)

// TestUsageReadingsSF58: see SCENARIOS SF-58. The scheduler's last usage reading of each kind is readable off the
// loop for the stats cost answer: the windows of a good reading, unknown without windows after a failed one.
func TestUsageReadingsSF58(t *testing.T) {
	parallel(t)
	t.Run("SF-58_last_reading_per_kind", func(t *testing.T) {
		h, u := usageHarness(t, usageConfig())
		now := h.clk.Now()
		u.set(kindCC, reading(42, now.Add(planReset), 7, now.Add(7*24*time.Hour)), nil)
		h.start()
		h.startOwner("a1")
		got := h.s.UsageReadings()
		if len(got) != 1 || got[0].Kind != kindCC || got[0].Unknown || len(got[0].Windows) != 2 ||
			got[0].Windows[0] != (model.UsageWindow{Name: quota.WindowFiveHour, UsedPct: 42, ResetsAt: now.Add(planReset)}) {
			t.Errorf("UsageReadings = %+v; want the claude reading at 42%% and 7%%", got)
		}
	})
	t.Run("SF-58_failed_reading_is_unknown", func(t *testing.T) {
		h, u := usageHarness(t, usageConfig())
		u.set(kindCC, quota.Reading{}, errUsageDown)
		h.start()
		h.addTask(ownerTask("a1"))
		h.planned("a1", 1)
		got := h.s.UsageReadings()
		if len(got) != 1 || !got[0].Unknown || len(got[0].Windows) != 0 {
			t.Errorf("UsageReadings = %+v; want one unknown reading without windows", got)
		}
	})
	t.Run("SF-58_no_usage_block_no_reading", func(t *testing.T) {
		h, _ := usageHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		if got := h.s.UsageReadings(); len(got) != 0 {
			t.Errorf("UsageReadings = %+v; want none", got)
		}
	})
}
