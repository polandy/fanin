package sched

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

// jumpClock moves its Manual by jump, once, right before the next wake it arms, as a test's Advance can.
type jumpClock struct {
	*clock.Manual
	jump  atomic.Int64
	armed atomic.Int64
}

func (c *jumpClock) After(d time.Duration) <-chan time.Time {
	c.Advance(time.Duration(c.jump.Swap(0)))
	ch := c.Manual.After(d)
	c.armed.Store(c.Now().Add(d).UnixNano())
	return ch
}

func (c *jumpClock) At(t time.Time) <-chan time.Time {
	c.Advance(time.Duration(c.jump.Swap(0)))
	ch := c.Manual.At(t)
	c.armed.Store(t.UnixNano())
	return ch
}

// Armed returns the deadline of the wake armed last.
func (c *jumpClock) Armed() time.Time {
	if n := c.armed.Load(); n != 0 {
		return time.Unix(0, n).UTC()
	}
	return time.Time{}
}

// see SCENARIOS WD-8
func TestLoopWake(t *testing.T) {
	t.Run("WD-8_the_pass_runs_when_the_clock_moves_while_the_loop_arms_its_wake", func(t *testing.T) {
		h := newHarness(t, testConfig())
		clk := &jumpClock{Manual: h.clk}
		h.loopClk = clk
		h.start()
		due := h.last.Load().pass
		clk.jump.Store(int64(ReconcileEvery))
		h.quiet()
		h.until(func() bool { return h.last.Load().pass.After(due) })
	})
	t.Run("WD-8_until_gives_up_with_the_test_name_and_the_loop_state", func(t *testing.T) {
		h := newHarness(t, testConfig())
		var got string
		h.onStuck = func(msg string) { got = msg }
		h.start()
		h.maxSteps = -1
		h.until(func() bool { return false })
		for _, want := range []string{t.Name(), "until gave up after 0 steps", "pass_due=" + epoch.Add(ReconcileEvery).Format(time.RFC3339)} {
			if !strings.Contains(got, want) {
				t.Errorf("give-up message = %q, want it to hold %q", got, want)
			}
		}
	})
}

// see SCENARIOS WD-8
func TestLoopStateParkedLate(t *testing.T) {
	now := epoch.Add(time.Hour)
	for _, tc := range []struct {
		name string
		l    *loopState
		want bool
	}{
		{"no wait yet", nil, false},
		{"wake unknown", &loopState{now: now, pass: now}, false},
		{"pass due, wake due", &loopState{now: now, pass: now, armed: now}, false},
		{"pass later, wake later", &loopState{now: now, pass: now.Add(time.Minute), armed: now.Add(time.Minute)}, false},
		{"pass due, wake later", &loopState{now: now, pass: now, armed: now.Add(time.Minute)}, true},
		{"retry due, wake later", &loopState{now: now, retry: now.Add(-time.Second), armed: now.Add(time.Minute)}, true},
		{"hold due, wake later", &loopState{now: now, held: map[string]time.Time{projAlpha: now}, armed: now.Add(time.Minute)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.l.parkedLate(); got != tc.want {
				t.Errorf("parkedLate(%v) = %v, want %v", tc.l, got, tc.want)
			}
		})
	}
}
