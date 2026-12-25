package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS SQ-50
func TestDrainedPastEventBudget(t *testing.T) {
	parallel(t)
	t.Run("SQ-50_drained_outlasts_background_work_past_the_event_budget", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		r.drained()
		from, release := r.harness.waits.Load(), make(chan struct{})
		last := from + 2*model.ObservationEventLimit
		r.onWait = func() {
			if r.harness.waits.Load() == last {
				close(release)
			}
		}
		r.onLoop(func(ctx context.Context) {
			r.s.goCounted(ctx, r.s.d.Log, func(context.Context) { <-release })
		})
		r.drained()
		if got := r.harness.waits.Load(); got < last {
			t.Errorf("drained returned at loop wait %d, want it to outlast the background work until %d", got, last)
		}
		if l := r.last.Load(); !l.settled() {
			t.Errorf("loop at its latest wait: %s, want it settled", l)
		}
	})
}

// see SCENARIOS SQ-22
func TestMarkerPastEventBudget(t *testing.T) {
	parallel(t)
	t.Run("SQ-22_a_dropped_marker_fails_the_test", func(t *testing.T) {
		h := newHarness(t, testConfig())
		for range model.ObservationEventLimit {
			h.marker()
		}
		got := ""
		h.onStuck = func(msg string) { got = msg }
		h.marker()
		if !strings.Contains(got, "marker dropped") {
			t.Errorf("a marker past the event budget reported %q, want it to fail the test as dropped", got)
		}
	})
}
