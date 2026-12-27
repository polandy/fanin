package sched

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// errStoreFault is the store read or write a storeFault fails.
// Fault sweep variants and the branch of the swept results.
const (
	faultRead   = "unreadable_read"
	faultWrite  = "unwritable_write"
	fixBranchA1 = "fix/a1"
	headSecond  = "head2"
	whyStuck    = "stuck"
)

var errStoreFault = fmt.Errorf("injected store fault: %w", sql.ErrConnDone)

// faultRaceStride is the least step between the fault points a sweep visits under -race, which slows a sweep tenfold.
const faultRaceStride = 16

// faultRaceCases is the step between the cases the result, step and timer sweeps visit under -race.
const faultRaceCases = 4

// racedOut reports whether a sweep leaves its i-th case to the run without -race.
func racedOut(i int) bool { return raceDetector && i%faultRaceCases != 0 }

// faultStride is the step between the fault points of a sweep over total store calls: each one; under -race the
// first and one past the middle, at least faultRaceStride apart.
func faultStride(total int64) int64 {
	if raceDetector {
		return max(faultRaceStride, total/2+1)
	}
	return 1
}

// storeFault fails the at-th store read or write the harness's loop makes while armed; calls off the loop pass.
type storeFault struct {
	t     *testing.T
	armed atomic.Bool
	at    atomic.Int64
	calls atomic.Int64
	fired atomic.Bool
	// mu guards next and skip: wire sets them while the store's background goroutines may already call f.
	mu sync.Mutex
	// next is the write hook a write runs after the fault's own check.
	next func(n int, op string) error
	// skip reports a loop call that belongs to no step, such as the harness's wait hook; a job's call is never skipped.
	skip func() bool
	// wholePass keeps f armed past the loop's next wait until its fault fired.
	wholePass bool
	// past reports that the loop handled the step under test; until then a wait keeps f armed.
	past func() bool
	// jobs counts the calls of the loop's background jobs instead of the loop's own.
	jobs bool
}

// onLoop counts a call of the harness's loop while armed and fails the at-th.
func (f *storeFault) onLoop() error {
	_, skip := f.hooks()
	if !f.armed.Load() || (skip != nil && !f.jobs && skip()) {
		return nil
	}
	if !f.counts() {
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
	if next, _ := f.hooks(); next != nil {
		return next(n, op)
	}
	return nil
}

// hooks returns f's write hook and skip func.
func (f *storeFault) hooks() (func(int, string) error, func() bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.next, f.skip
}

// wire sets f's write hook and skip func.
func (f *storeFault) wire(next func(int, string) error, skip func() bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next, f.skip = next, skip
}

// arm counts the loop's calls from zero and fails call at; 0 fails none.
func (f *storeFault) arm(at int64) {
	f.calls.Store(0)
	f.at.Store(at)
	f.fired.Store(false)
	f.armed.Store(true)
}

// faultPass arms f at the given read, lets a reconcile pass run, disarms f and waits until the loop parks; it returns
// the loop reads it saw.
func (h *harness) faultPass(f *storeFault, at int64) int64 {
	h.t.Helper()
	h.noBackground()
	f.arm(at)
	h.clk.Advance(ReconcileEvery)
	h.onLoop(func(context.Context) {})
	var calls int64
	h.onLoop(func(context.Context) { // on the loop: a step still under the fault ends before the test moves the clock
		f.armed.Store(false)
		calls = f.calls.Load()
	})
	return calls
}

// faultedIdle is the idle fixture at its fixed point with f on its store. At a loop wait after its fault f disarms
// and moves the clock past each pending retry and hold; without wholePass it disarms at every wait.
func faultedIdle(t *testing.T, f *storeFault, opt store.Option) *idleRig {
	r := idleFixture(t, opt)
	f.wire(r.wc.Hook, r.inWait.Load)
	r.fixedPoint()
	r.retryFaults(f)
	r.unchecked.Store(true)
	return r
}

// retryFaults makes the loop's waits disarm f: after its fault they move the clock past each pending retry and hold;
// without wholePass f disarms at every wait.
func (h *harness) retryFaults(f *storeFault) {
	h.t.Helper()
	h.clockHook.Store(true)
	wait := h.onWait
	hook := func() {
		if wait != nil {
			wait()
		}
		if !f.fired.Load() && !f.armed.Load() {
			return
		}
		if f.fired.Load() {
			f.armed.Store(false)
			due := h.s.retryAt
			for _, at := range h.s.errHold {
				if at.After(due) {
					due = at
				}
			}
			if d := due.Sub(h.clk.Now()); d > 0 {
				h.clk.Advance(d)
			}
		} else if !f.wholePass && (f.past == nil || f.past()) {
			f.armed.Store(false)
		}
	}
	// The loop reads onWait at each wait, so it is replaced on the loop.
	h.onLoop(func(context.Context) { h.onWait = hook })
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
		model.EventTokenUsage, model.EventTaskState, model.EventRunState}
	tasks := []struct {
		project string
		id      model.TaskID
	}{{projAlpha, "a1"}, {projAlpha, "f1"}, {projGamma, "g1"}}
	var out []model.Event
	for _, tk := range tasks {
		for _, typ := range types {
			ev := model.Event{Type: typ, Project: tk.project, TaskID: tk.id, RunID: RunID(tk.id, 1)}
			if typ == model.EventTaskState {
				ev.From, ev.To = model.TaskQueued, model.TaskRunning
			}
			out = append(out, ev)
		}
	}
	return out
}

// see SCENARIOS WD-8
func TestStoreFaultSweep(t *testing.T) {
	parallel(t)
	t.Run("WD-8_each_unreadable_read_of_a_reconcile_pass_is_a_failed_step_and_retried", func(t *testing.T) {
		h := newHarness(t, testConfig())
		f := newSkipFault(t, h.inWait.Load)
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
		for at := int64(1); at <= total; at += faultStride(total) {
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
		for at := int64(1); at <= total; at += faultStride(total) {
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
		{faultRead, func(f *storeFault) store.Option { return store.WithReadHook(f.read) }},
		{faultWrite, func(f *storeFault) store.Option { return store.WithWriteHook(f.write) }},
	} {
		t.Run("WD-8_each_"+c.name+"_of_an_event_step_is_retried_to_the_fixed_point", func(t *testing.T) {
			f := &storeFault{t: t}
			r := faultedIdle(t, f, c.opt(f))
			r.eventStep(f, 0)
			total := f.calls.Load()
			if total == 0 {
				t.Fatal("the event step made no store call")
			}
			for at := int64(1); at <= total; at += faultStride(total) {
				r.eventStep(f, at)
			}
			r.pass() // a fault can leave a run unwatched for the next pass to repair
			r.unchecked.Store(false)
			r.fixedPoint()
		})
	}
}

// faultResults are the results a working owner run reports, one per shape the loop handles on report.
var faultResults = []model.Result{
	{Kind: model.ResultDonePR, PR: 7, Branch: fixBranchA1},
	{Kind: model.ResultPushed, Branch: fixBranchA1},
	{Kind: model.ResultCommitted, Branch: fixBranchA1},
	{Kind: model.ResultNothing, Text: "nothing to do"},
	{Kind: model.ResultIssue, Issue: 12},
	{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which base?"},
	{Kind: model.ResultBlocked, Reason: model.ReasonVerifyRedOutsideDiff, Test: "internal/x/x_test.go:3", Text: "red"},
	{Kind: model.ResultBlocked, Reason: model.ReasonNeedsSecret, Text: "which token?"},
	{Kind: model.ResultBlocked, Reason: model.ReasonEnvBroken, Text: "no go toolchain"},
}

// faultEnd is how a run under a fault ended: the task's state, the store calls counted and whether a hold is open.
type faultEnd struct {
	state model.TaskState
	calls int64
	held  bool
}

// faultRig builds a harness whose loop is not started yet and returns it with the call that starts the run a1.
type faultRig func(t *testing.T) (*harness, func() model.Run)

// ownerRig is the plain harness with owner task a1.
func ownerRig(t *testing.T) (*harness, func() model.Run) {
	h := newHarness(t, testConfig())
	return h, func() model.Run { return h.startOwner("a1") }
}

// mergeFaultRig is the merge rig, whose green PR of a1 gates and merges.
func mergeFaultRig(t *testing.T) (*harness, func() model.Run) {
	r := prRig(t, mergeConfig())
	return r.harness, func() model.Run { return r.startPR("a1", "") }
}

// settlePasses bounds the reconcile periods a faulted report gets to reach the end it reaches without a fault.
const settlePasses = 24

// resultUnder reports res for a fresh run of rig with f armed at at, retries the failed step and returns the task's
// state, once it is want (an empty want: terminal) or after settlePasses periods, and the loop's store calls while armed.
func resultUnder(t *testing.T, rig faultRig, opt func(*storeFault) store.Option, res model.Result, at int64,
	want model.TaskState) faultEnd {
	t.Helper()
	return actUnder(t, rig, opt, func(h *harness, run model.Run) { h.report(run, res) }, at, want)
}

// actUnder is resultUnder with act in place of the report.
func actUnder(t *testing.T, rig faultRig, opt func(*storeFault) store.Option, act func(*harness, model.Run), at int64,
	want model.TaskState) faultEnd {
	t.Helper()
	h, begin := rig(t)
	f := newSkipFault(t, h.inWait.Load)
	h.storeOpts = append(h.storeOpts, opt(f))
	h.reopen()
	h.start()
	run := begin()
	h.quiet()
	h.unchecked.Store(true)
	h.retryFaults(f)
	h.noBackground()
	before := h.cursor.Load()
	f.past = func() bool { return h.cursor.Load() > before }
	f.arm(at)
	act(h, run)
	if !f.jobs {
		h.until(func() bool { return !f.armed.Load() })
	}
	h.quiet()
	// A period only counts once the loop's background jobs ended, so a starved job cannot burn the passes.
	settle := func() {
		h.untilOff(func() bool { return h.s.background.Load() == 0 })
		h.advance(ReconcileEvery)
	}
	settle()
	settle()
	state := h.task("a1").State
	for i := 0; (want == "" && !state.Terminal() || want != "" && state != want) && i < settlePasses; i++ {
		settle()
		state = h.task("a1").State
	}
	f.armed.Store(false)
	holds, err := h.st.Holds(context.Background(), projAlpha)
	if err != nil {
		t.Fatalf("read the holds of %s: %v", projAlpha, err)
	}
	h.stop()
	return faultEnd{state: state, calls: f.calls.Load(), held: len(holds) > 0}
}

// ownerResults pairs each of faultResults with the plain owner rig.
func ownerResults() []struct {
	name string
	rig  faultRig
	res  model.Result
} {
	var out []struct {
		name string
		rig  faultRig
		res  model.Result
	}
	for _, res := range faultResults {
		out = append(out, struct {
			name string
			rig  faultRig
			res  model.Result
		}{string(res.Kind) + string(res.Reason), ownerRig, res})
	}
	return out
}

// see SCENARIOS WD-8
func TestFaultWindow(t *testing.T) {
	parallel(t)
	t.Run("WD-8_a_fault_window_opens_after_the_loop_read_every_event", func(t *testing.T) {
		opt := func(f *storeFault) store.Option { return store.WithReadHook(f.read) }
		actUnder(t, ownerRig, opt, func(h *harness, run model.Run) {
			last, err := h.st.LastEventSeq(h.ctx())
			if err != nil {
				t.Fatalf("read the last event seq: %v", err)
			}
			if read := h.cursor.Load(); read != last {
				t.Errorf("fault window opened with the loop at event %d of %d", read, last)
			}
			h.report(run, donePR)
		}, 0, "")
	})
}

// see SCENARIOS WD-8
func TestResultFaultSweep(t *testing.T) {
	parallel(t)
	for _, c := range []struct {
		name string
		opt  func(*storeFault) store.Option
	}{
		{faultRead, func(f *storeFault) store.Option { return store.WithReadHook(f.read) }},
		{faultWrite, func(f *storeFault) store.Option { return store.WithWriteHook(f.write) }},
	} {
		for i, rc := range append([]struct {
			name string
			rig  faultRig
			res  model.Result
		}{{"merged_done_pr", mergeFaultRig, donePR}, {"widened_done_pr", widenFaultRig, donePR}, {"reviewed_done_pr", reviewFaultRig, donePR},
			{"arbitrated_done_pr", arbiterFaultRig, donePR}},
			ownerResults()...) {
			if racedOut(i) {
				continue
			}
			res := rc.res
			t.Run("WD-8_each_"+c.name+"_of_a_"+rc.name+"_report_is_retried", func(t *testing.T) {
				base := resultUnder(t, rc.rig, c.opt, res, 0, "")
				want, total := base.state, base.calls
				if total == 0 {
					t.Fatal("handling the report made no store call")
				}
				for at := int64(1); at <= total; at += faultStride(total) {
					if got := resultUnder(t, rc.rig, c.opt, res, at, want).state; got != want {
						t.Errorf("fault at store call %d of %d: task ends %s, want %s as without a fault", at, total, got, want)
					}
				}
			})
		}
	}
}

// newSkipFault is a storeFault that skips the loop calls skip reports.
func newSkipFault(t *testing.T, skip func() bool) *storeFault {
	f := &storeFault{t: t}
	f.wire(nil, skip)
	return f
}
