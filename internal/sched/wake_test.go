package sched

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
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
	parallel(t)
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
	// closeOwn's order (CH-8): the driver already took the loop's latest wait, as onLoop's own until can, and the
	// read after it fails, so until asks for a step nothing owes it while the loop parks.
	t.Run("WD-8_until_wakes_a_parked_loop_whose_latest_wait_the_driver_took", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.quiet()
		n, reads := h.waits.Load(), 0
		h.until(func() bool { reads++; return reads > 1 })
		if got := h.waits.Load() - n; got != 1 {
			t.Errorf("loop waits = %d, want the one step until woke", got)
		}
	})
	// The review's order: a step that posted no wake returns on wait k, the next one posts its wake while the loop is
	// still between handing k over and going back to its select; that wake must outlive the handoff of k.
	// unread forces quiet's order: the loop read the marker and still holds the wait that read it.
	for _, c := range []struct {
		name   string
		unread bool
	}{
		{"WD-8_a_wake_posted_after_a_handoff_survives_it", false},
		{"WD-8_a_wake_posted_after_a_handoff_survives_it_while_the_wait_that_read_the_marker_is_not_taken", true},
	} {
		t.Run(c.name, func(t *testing.T) { wakeAfterHandoff(t, c.unread) })
	}
	// The wake settle posted is withdrawn at a wait another reader took: settle must post a fresh one, not wait on it.
	t.Run("WD-8_settle_wakes_again_when_its_wake_is_withdrawn_at_a_wait_it_did_not_take", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.quiet()
		var wakes int
		h.woken = func() {
			if wakes++; wakes == 1 {
				<-h.waiting // another reader takes the wait the first wake stepped to
			}
		}
		h.settle()
		if wakes != 2 {
			t.Errorf("wakes settle posted = %d, want a second one after its first was withdrawn at a wait it did not take", wakes)
		}
	})
	t.Run("WD-8_settle_wakes_a_parked_loop_that_owes_no_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.quiet()
		n := h.waits.Load()
		h.settle()
		if got := h.waits.Load() - n; got != 1 {
			t.Errorf("loop waits = %d, want the one step settle woke", got)
		}
		if got := h.s.background.Load(); got != 0 {
			t.Errorf("background = %d, want no wake left behind", got)
		}
	})
	for _, c := range []struct {
		name  string
		drive func(h *harness)
	}{
		{"until", func(h *harness) { h.until(func() bool { return false }) }},
		{"onLoopUntil", func(h *harness) { h.onLoopUntil(func() bool { return h.s.reconcileAt.IsZero() }) }},
	} {
		t.Run("WD-8_"+c.name+"_on_a_parked_loop_with_nothing_due_gives_up_with_the_test_name_and_the_loop_state", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.start()
			h.quiet()
			var got string
			h.onStuck = func(msg string) { got = msg }
			c.drive(h)
			for _, want := range []string{t.Name(), "the loop parked with nothing due", "loop at its latest wait: now="} {
				if !strings.Contains(got, want) {
					t.Errorf("give-up message = %q, want it to hold %q", got, want)
				}
			}
		})
	}
	t.Run("WD-8_quiet_gives_up_at_once_while_a_failed_step_holds_the_loop", func(t *testing.T) {
		h, run := measuredHarness(t, 100, 100, 100, 100, 100)
		h.sql(`CREATE TRIGGER fault_over_budget BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = 'token_over_budget')
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		h.spend(run.ID, model.Budget{BillableTokens: 300})
		h.until(h.logged(stepFailed))
		var got string
		h.onStuck = func(msg string) { got = msg }
		h.quiet()
		for _, want := range []string{t.Name(), "held by a failed step", "held=map[" + projAlpha + ":"} {
			if !strings.Contains(got, want) {
				t.Errorf("give-up message = %q, want it to hold %q", got, want)
			}
		}
	})
}

// see SCENARIOS WD-8
func TestLoopStateHeldPast(t *testing.T) {
	now := epoch.Add(time.Hour)
	for _, tc := range []struct {
		name string
		l    *loopState
		want bool
	}{
		{"no state", nil, false},
		{"not held", &loopState{now: now}, false},
		{"retry later", &loopState{now: now, retry: now.Add(time.Second)}, true},
		{"retry due", &loopState{now: now, retry: now}, false},
		{"hold later", &loopState{now: now, held: map[string]time.Time{projAlpha: now.Add(time.Second)}}, true},
		{"hold due", &loopState{now: now, held: map[string]time.Time{projAlpha: now}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.l.heldPast(now); got != tc.want {
				t.Errorf("heldPast(%v, %s) = %v, want %v", tc.l, now, got, tc.want)
			}
		})
	}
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

// wakeAfterHandoff is WD-8's handoff order; unread lets the loop read a fresh marker and hand that wait over late.
func wakeAfterHandoff(t *testing.T, unread bool) {
	h := newHarness(t, testConfig())
	var target atomic.Int64
	var hold atomic.Bool
	ran := false // the loop's own: its step took the test's post
	reached, goOn := make(chan struct{}), make(chan struct{})
	h.onWait = func() {
		if hold.CompareAndSwap(true, false) {
			close(reached)
			<-goOn
		}
	}
	held, release := make(chan struct{}), make(chan struct{})
	h.handed = func(wait int64) {
		if ran {
			ran = false
			target.Store(wait)
			close(held)
			<-release
		}
	}
	h.start()
	h.quiet()
	if unread {
		h.settle() // takes a wait quiet left, so the next onWait is a later step's
		hold.Store(true)
		h.marker()
		<-reached
		close(goOn)
	}
	h.posting.Add(1) // counted work on its way: the next step posts no wake of its own
	h.postOff(t.Context(), func(context.Context) { ran = true })
	// Take every wait up to the post's: quiet may leave the wait that read its marker untaken.
	for taking := true; taking; {
		select {
		case <-h.waiting:
		case <-held:
			taking = false
		}
	}
	woke := make(chan *pokeWake, 1)
	h.woken = func() {
		h.pokeMu.Lock()
		defer h.pokeMu.Unlock()
		select {
		case woke <- h.poke:
		default:
		}
	}
	h.posted()
	settled := make(chan struct{})
	go func() { defer close(settled); h.settle() }()
	p := <-woke
	close(release)
	<-p.settled
	if !p.woke {
		t.Errorf("the wake posted after the loop handed wait %d over was withdrawn before the loop took it", target.Load())
		h.postOff(t.Context(), func(context.Context) {}) // the driver waits for a step nothing owes it: give it one
	}
	<-settled
}
