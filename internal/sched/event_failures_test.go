package sched

import (
	"database/sql"
	"errors"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// opBumpEventAttempt is the store's name of the write that counts an event's attempt.
const opBumpEventAttempt = "BumpEventAttempt"

// crashAfterBump is a write hook that lets the attempt counter commit and crashes every write after it, as a
// fanind that dies while applying the event.
func crashAfterBump() (hook func(int, string) error, crashed func() bool) {
	var mu sync.Mutex
	var down func(int, string) error
	hook = func(n int, op string) error {
		mu.Lock()
		defer mu.Unlock()
		if down != nil {
			return down(n, op)
		}
		if op == opBumpEventAttempt {
			down = storetest.CrashAt(n + 1)
		}
		return nil
	}
	crashed = func() bool {
		mu.Lock()
		defer mu.Unlock()
		return down != nil
	}
	return hook, crashed
}

// crashedApply stops the scheduler as a crash does and starts a fresh one on the same database with opts.
func (h *harness) crashedApply(opts ...store.Option) {
	h.t.Helper()
	h.faults, h.storeOpts = nil, opts
	if err := h.endLoop(); err != nil {
		h.t.Logf("Run after the crash = %v", err)
	}
	h.cancel = nil
	h.drain()
	h.snap = nil
	h.reopen()
	h.start()
}

// failureRows are the attempts of each seq in event_failures.
func (h *harness) failureRows() map[int64]int {
	h.t.Helper()
	db, err := sql.Open("sqlite", "file:"+h.path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			h.t.Error(err)
		}
	}()
	rows, err := db.QueryContext(h.t.Context(), `SELECT seq, attempts FROM event_failures`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			h.t.Error(err)
		}
	}()
	out := map[int64]int{}
	for rows.Next() {
		var seq int64
		var n int
		if err := rows.Scan(&seq, &n); err != nil {
			h.t.Fatal(err)
		}
		out[seq] = n
	}
	if err := rows.Err(); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// crashLoop starts a stalled run, appends its progress event and crashes the scheduler n times while it applies
// the event; it returns the run and the scheduler running without a hook.
func crashLoop(t *testing.T, n int) (*harness, model.Run) {
	t.Helper()
	h := newHarness(t, testConfig())
	h.start()
	run := h.startOwner("a1")
	h.stall(run)
	for i := range n {
		hook, crashed := crashAfterBump()
		h.crashedApply(store.WithWriteHook(hook))
		if i == 0 {
			h.appendEvents(progressOf(projAlpha, run.TaskID, run.ID))
		}
		h.until(crashed)
	}
	h.crashedApply()
	return h, run
}

// stopAfterBump is a write hook that stops the scheduler's ctx at the first write after the attempt counter and
// refuses that write, as a shutdown that cuts the apply short.
func (h *harness) stopAfterBump() (hook func(int, string) error, stopped func() bool) {
	var mu sync.Mutex
	armed, done := false, false
	hook = func(_ int, op string) error {
		mu.Lock()
		defer mu.Unlock()
		if op == opBumpEventAttempt {
			armed = true
			return nil
		}
		if armed && !done {
			done = true
			h.cancel()
			return errors.New("stopped mid-apply")
		}
		return nil
	}
	stopped = func() bool {
		mu.Lock()
		defer mu.Unlock()
		return done
	}
	return hook, stopped
}

// see SCENARIOS RP-37, RP-38, RP-39, RP-40
func TestPersistedEventFailures(t *testing.T) {
	parallel(t)
	t.Run("RP-37_five_crashes_while_applying_an_event_quarantine_it_after_the_restart", func(t *testing.T) {
		h, run := crashLoop(t, EventAttempts)
		h.until(h.hasEvent(run.TaskID, model.EventQuarantined))
		h.quiet()
		if got := h.run(run.ID).State; got != model.RunStalled {
			t.Errorf("run = %s, want stalled: the quarantined event is skipped, not applied", got)
		}
		if got := h.failureRows(); len(got) != 0 {
			t.Errorf("event_failures = %v, want no row once the event is quarantined", got)
		}
	})

	t.Run("RP-38_successful_apply_after_crashes_removes_the_row", func(t *testing.T) {
		h, run := crashLoop(t, EventAttempts-2)
		h.until(h.runIn(run.ID, model.RunWorking))
		h.quiet()
		if got := h.failureRows(); len(got) != 0 {
			t.Errorf("event_failures = %v, want no row after the successful apply", got)
		}
		if got := h.events(run.TaskID, model.EventQuarantined); len(got) != 0 {
			t.Errorf("quarantine events = %q, want none below %d attempts", got, EventAttempts)
		}
	})

	t.Run("RP-39_store_error_counting_the_attempt_stops_the_step_without_applying", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.stall(run)
		h.crashedApply(store.WithWriteHook(failWrites(opBumpEventAttempt, 1)))
		h.appendEvents(progressOf(projAlpha, run.TaskID, run.ID))
		h.until(func() bool { return h.failures() >= 1 })
		if got := h.run(run.ID).State; got != model.RunStalled {
			t.Fatalf("run = %s, want stalled: no apply without a counted attempt", got)
		}
		h.clk.Advance(RetryAfter)
		h.until(h.runIn(run.ID, model.RunWorking))
	})

	t.Run("RP-40_a_stop_by_ctx_while_applying_gives_the_counted_attempt_back", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.stall(run)
		hook, stopped := h.stopAfterBump()
		h.crashedApply(store.WithWriteHook(hook))
		h.appendEvents(progressOf(projAlpha, run.TaskID, run.ID))
		err := <-h.done
		h.done <- err // the cleanup of the harness reads it
		if !stopped() {
			t.Fatalf("Run ended = %v before the apply was cut short", err)
		}
		if got := h.failureRows(); len(got) != 0 {
			t.Errorf("event_failures = %v, want the attempt of the stopped apply given back", got)
		}
	})

	t.Run("RP-40_a_drain_refusal_while_applying_gives_the_counted_attempt_back", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.stall(run)
		var mu sync.Mutex
		armed, refused := false, false
		h.crashedApply(store.WithWriteHook(func(_ int, op string) error {
			mu.Lock()
			defer mu.Unlock()
			if op == opBumpEventAttempt {
				armed = true
				return nil
			}
			if armed && !refused {
				refused = true
				return drain.ErrDraining
			}
			return nil
		}))
		h.appendEvents(progressOf(projAlpha, run.TaskID, run.ID))
		h.until(func() bool {
			mu.Lock()
			got := refused
			mu.Unlock()
			return got && len(h.failureRows()) == 0
		})
	})

	t.Run("RP-40_a_stop_of_an_idle_loop_counts_no_attempt", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.until(func() bool { return true })
		h.cancel()
		err := <-h.done
		h.done <- err // the cleanup of the harness reads it
		if err != nil {
			t.Errorf("Run after the stop = %v, want nil", err)
		}
		if got := h.failureRows(); len(got) != 0 {
			t.Errorf("event_failures = %v, want none", got)
		}
	})
}
