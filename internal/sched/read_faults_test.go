package sched

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// errStoreFault is the store read or write a storeFault fails.
var errStoreFault = errors.New("injected store fault")

// storeFault fails the at-th store read or write the harness's loop makes while armed; calls off the loop pass.
type storeFault struct {
	t     *testing.T
	armed atomic.Bool
	at    atomic.Int64
	calls atomic.Int64
	fired atomic.Bool
	// next is the write hook a write runs after the fault's own check.
	next func(n int, op string) error
	// skip reports a call that belongs to no step, such as the harness's wait hook.
	skip func() bool
	// wholePass keeps f armed past the loop's next wait until its fault fired.
	wholePass bool
}

// onLoop counts a call of the harness's loop while armed and fails the at-th.
func (f *storeFault) onLoop() error {
	if !f.armed.Load() || (f.skip != nil && f.skip()) {
		return nil
	}
	if v, ok := loopGoroutines.Load(goroutineID()); !ok || v != errorReporter(f.t) {
		return nil
	}
	if f.calls.Add(1) == f.at.Load() {
		f.fired.Store(true)
		return errStoreFault
	}
	return nil
}

func (f *storeFault) read(string) error { return f.onLoop() }

func (f *storeFault) write(n int, op string) error {
	if err := f.onLoop(); err != nil {
		return err
	}
	if f.next != nil {
		return f.next(n, op)
	}
	return nil
}

// arm counts the loop's calls from zero and fails call at; 0 fails none.
func (f *storeFault) arm(at int64) {
	f.calls.Store(0)
	f.at.Store(at)
	f.fired.Store(false)
	f.armed.Store(true)
}

// noBackground waits until no counted goroutine is left, letting the loop run whatever they post meanwhile; a
// goroutine's count drops after its last post, so the loop's waits alone do not see it.
func (h *harness) noBackground() {
	for h.s.background.Load() != 0 {
		select {
		case <-h.waiting:
		default:
			runtime.Gosched()
		}
	}
}

// faultPass arms f at the given read, lets a reconcile pass run and disarms f; it returns the loop reads it saw.
func (h *harness) faultPass(f *storeFault, at int64) int64 {
	h.t.Helper()
	h.noBackground()
	f.arm(at)
	h.clk.Advance(ReconcileEvery)
	h.onLoop(func(context.Context) {})
	f.armed.Store(false)
	return f.calls.Load()
}

// faultedIdle is the idle fixture at its fixed point with f on its store. At a loop wait after its fault f disarms
// and moves the clock past each pending retry and hold; without wholePass it disarms at every wait.
func faultedIdle(t *testing.T, f *storeFault, opt store.Option) *idleRig {
	r := idleFixture(t, opt)
	f.next, f.skip = r.wc.Hook, r.inWait.Load
	r.fixedPoint()
	wait := r.onWait
	r.onWait = func() {
		wait()
		if !f.armed.Load() {
			return
		}
		if f.fired.Load() {
			f.armed.Store(false)
			due := r.s.retryAt
			for _, at := range r.s.errHold {
				if at.After(due) {
					due = at
				}
			}
			if d := due.Sub(r.clk.Now()); d > 0 {
				r.clk.Advance(d)
			}
		} else if !f.wholePass {
			f.armed.Store(false)
		}
	}
	r.unchecked.Store(true)
	return r
}

// eventStep appends faultEvents, lets the step that reads them run under f armed at at, and waits until the loop
// handled them and its background work is done.
func (r *idleRig) eventStep(f *storeFault, at int64) {
	r.t.Helper()
	f.arm(at)
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, ev := range faultEvents() {
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		return nil
	})
	r.until(func() bool { return !f.armed.Load() })
	r.quiet()
	r.noBackground()
}

// idleStep runs a reconcile pass under f armed at at.
func (r *idleRig) idleStep(f *storeFault, at int64) {
	r.t.Helper()
	f.arm(at)
	r.clk.Advance(ReconcileEvery)
	r.pass()
	f.armed.Store(false)
}

// faultEvents are store events of the idle fixture's runs whose handlers read and write the store on the loop.
func faultEvents() []model.Event {
	types := []model.EventType{model.EventProgress, model.EventFixDuplicate, model.EventOwnerGo, model.EventHoldSet,
		model.EventHoldLifted, model.EventTaskCancelled, model.EventMerged, model.EventTaskResumed, model.EventScopeWidened,
		model.EventQuestionAsked, model.EventQuestionAnswered, model.EventGateRetried, model.EventResultReported,
		model.EventTokenUsage}
	tasks := []struct {
		project string
		id      model.TaskID
	}{{projAlpha, "a1"}, {projAlpha, "f1"}, {projGamma, "g1"}}
	var out []model.Event
	for _, tk := range tasks {
		for _, typ := range types {
			out = append(out, model.Event{Type: typ, Project: tk.project, TaskID: tk.id, RunID: RunID(tk.id, 1)})
		}
	}
	return out
}

// see SCENARIOS WD-8
func TestStoreFaultSweep(t *testing.T) {
	t.Run("WD-8_each_unreadable_read_of_a_reconcile_pass_is_a_failed_step_and_retried", func(t *testing.T) {
		h := newHarness(t, testConfig())
		f := &storeFault{t: t, skip: h.inWait.Load}
		h.storeOpts = append(h.storeOpts, store.WithReadHook(f.read))
		h.reopen()
		h.start()
		h.startOwner("a1")
		h.startOwner("a2")
		h.addTask(ownerTask("a3"))
		h.quiet()
		h.unchecked.Store(true)
		total := h.faultPass(f, 0)
		if total == 0 {
			t.Fatal("a reconcile pass read nothing from the store")
		}
		for at := int64(1); at <= total; at++ {
			h.faultPass(f, at)
		}
		h.unchecked.Store(false)
		h.advance(ReconcileEvery)
		if !strings.Contains(h.logs.String(), errStoreFault.Error()) {
			t.Error("no failed read was logged")
		}
	})

	t.Run("WD-8_each_unreadable_read_of_an_idle_pass_is_retried_to_the_fixed_point", func(t *testing.T) {
		f := &storeFault{t: t, wholePass: true}
		r := faultedIdle(t, f, store.WithReadHook(f.read))
		r.idleStep(f, 0)
		total := f.calls.Load()
		for at := int64(1); at <= total; at++ {
			r.idleStep(f, at)
		}
		r.pass() // a fault can leave a run unwatched for the next pass to repair
		r.unchecked.Store(false)
		r.fixedPoint()
	})

	for _, c := range []struct {
		name string
		opt  func(*storeFault) store.Option
	}{
		{"unreadable_read", func(f *storeFault) store.Option { return store.WithReadHook(f.read) }},
		{"unwritable_write", func(f *storeFault) store.Option { return store.WithWriteHook(f.write) }},
	} {
		t.Run("WD-8_each_"+c.name+"_of_an_event_step_is_retried_to_the_fixed_point", func(t *testing.T) {
			f := &storeFault{t: t}
			r := faultedIdle(t, f, c.opt(f))
			r.eventStep(f, 0)
			total := f.calls.Load()
			if total == 0 {
				t.Fatal("the event step made no store call")
			}
			for at := int64(1); at <= total; at++ {
				r.eventStep(f, at)
			}
			r.pass() // a fault can leave a run unwatched for the next pass to repair
			r.unchecked.Store(false)
			r.fixedPoint()
		})
	}
}
