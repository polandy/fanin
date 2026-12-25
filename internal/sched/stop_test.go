package sched

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

// stopClock is a loop clock that counts the wakes the loop arms once stopped is set.
type stopClock struct {
	*clock.Manual
	stopped atomic.Bool
	after   atomic.Int64
}

func (c *stopClock) At(t time.Time) <-chan time.Time {
	if _, onLoop := loopGoroutines.Load(goroutineID()); onLoop && c.stopped.Load() {
		c.after.Add(1)
	}
	return c.Manual.At(t)
}

// Armed is unknown: the zero time.
func (c *stopClock) Armed() time.Time { return time.Time{} }

// see SCENARIOS RP-28
func TestStopRunsNoStep(t *testing.T) {
	parallel(t)
	t.Run("RP-28_a_stop_posted_on_the_loop_runs_no_step_after_it", func(t *testing.T) {
		h := newHarness(t, testConfig())
		clk := &stopClock{Manual: h.clk}
		h.loopClk = clk
		h.start()
		h.startOwner("a1")
		h.quiet()
		go h.s.post(context.Background(), func(context.Context) { h.cancel(); clk.stopped.Store(true) })
		h.untilOff(clk.stopped.Load)
		if err := h.endLoop(); err != nil {
			t.Fatalf("Run after the stop = %v, want nil", err)
		}
		h.cancel = nil
		if n := clk.after.Load(); n != 0 {
			t.Errorf("wakes armed after the stop = %d, want 0: a step ran on the cancelled ctx", n)
		}
	})

	t.Run("RP-28_a_stop_while_the_loop_waits_ends_it_without_a_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		clk := &stopClock{Manual: h.clk}
		h.loopClk = clk
		h.start()
		h.quiet()
		h.noBackground()
		h.quiet()
		clk.stopped.Store(true)
		h.cancel()
		if err := h.loopEnded(); err != nil {
			t.Fatalf("Run after the stop = %v, want nil", err)
		}
		if n := clk.after.Load(); n != 0 {
			t.Errorf("wakes armed after the stop = %d, want 0: a step ran on the cancelled ctx", n)
		}
	})
}
