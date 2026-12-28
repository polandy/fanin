package verify

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	endReason = "run succeeded"
)

var (
	heavyA = config.VerifyStep{Name: stepTest, Run: "make test-a", Heavy: true}
	heavyB = config.VerifyStep{Name: stepTest, Run: "make test-b", Heavy: true}
	heavyC = config.VerifyStep{Name: stepTest, Run: "make test-c", Heavy: true}
)

// lockedBuffer is a log sink the test reads while the service writes it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// hostRunner fakes a host: a wrapped step runs until the test releases it or the kill script ends its group. killErr
// fails the kill of a running step; once the step returned, the kill finds nothing left and succeeds.
type hostRunner struct {
	mu       sync.Mutex
	started  chan string
	steps    map[string]chan struct{} // pgid file of each running step -> closed when its group is killed
	release  map[string]chan struct{} // step text -> closed by the test to end the step
	killErr  error
	kills    chan error
	timeout  bool // a wrapped step ends on its limit at once
	cleans   chan error
	cleanErr error
}

func newHostRunner() *hostRunner {
	return &hostRunner{started: make(chan string, 8), steps: map[string]chan struct{}{},
		release: map[string]chan struct{}{}, kills: make(chan error, 8), cleans: make(chan error, 8)}
}

// releaseCh is the channel that ends the step with text step.
func (h *hostRunner) releaseCh(step string) chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch, ok := h.release[step]
	if !ok {
		ch = make(chan struct{})
		h.release[step] = ch
	}
	return ch
}

func (h *hostRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if len(cmd.Argv) < 3 || cmd.Argv[0] != "sh" {
		return runtime.Result{}, nil
	}
	if len(cmd.Argv) == 3 {
		h.started <- cmd.Argv[2]
		<-h.releaseCh(cmd.Argv[2])
		return runtime.Result{}, nil
	}
	switch cmd.Argv[2] {
	case killScript:
		h.mu.Lock()
		var err error
		if ch, ok := h.steps[cmd.Argv[4]]; ok {
			err = h.killErr
			if err == nil {
				close(ch)
				delete(h.steps, cmd.Argv[4])
			}
		}
		h.mu.Unlock()
		h.kills <- err
		return runtime.Result{}, err
	case cleanScript:
		h.mu.Lock()
		err := h.cleanErr
		h.mu.Unlock()
		h.cleans <- err
		return runtime.Result{}, err
	case wrapScript:
		killed := make(chan struct{})
		h.mu.Lock()
		h.steps[cmd.Argv[4]] = killed
		timeout := h.timeout
		h.mu.Unlock()
		step := cmd.Argv[len(cmd.Argv)-1]
		if timeout {
			h.started <- step
			return runtime.Result{}, runtime.ErrTimeout
		}
		release := h.releaseCh(step)
		h.started <- step
		select {
		case <-release:
			h.mu.Lock()
			delete(h.steps, cmd.Argv[4])
			h.mu.Unlock()
			return runtime.Result{}, nil
		case <-killed:
			return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 137}
		}
	}
	return runtime.Result{}, nil
}

// bell is the store's Changed channel, rung by the test after a run ended.
type bell struct {
	mu sync.Mutex
	ch chan struct{}
}

func newBell() *bell { return &bell{ch: make(chan struct{})} }

func (b *bell) changed() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ch
}

func (b *bell) ring() {
	b.mu.Lock()
	defer b.mu.Unlock()
	close(b.ch)
	b.ch = make(chan struct{})
}

// endBook is the store's answer which runs ended.
type endBook struct {
	mu      sync.Mutex
	ended   map[model.RunID]bool
	err     error
	checked chan model.RunID // each run checked while err is set
}

func (e *endBook) check(_ context.Context, id model.RunID) (string, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		select {
		case e.checked <- id:
		default:
		}
		return "", false, e.err
	}
	if e.ended[id] {
		return endReason, true, nil
	}
	return "", false, nil
}

func (e *endBook) end(id model.RunID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ended[id] = true
}

// endEnv is a verify service with run-end watching, three runs of three projects on one host and a drain.
type endEnv struct {
	s     *Service
	h     *hostRunner
	clk   *signalClock
	bell  *bell
	book  *endBook
	drain *drain.State
	log   *lockedBuffer
}

func newEndEnv(t *testing.T) *endEnv {
	t.Helper()
	h, clk := newHostRunner(), &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 8)}
	runs := runsOf(map[model.RunID]string{"r1": projAlpha, "r2": projBeta, "r3": projGamma})
	s := newService(t, h, clk, runs, project(projAlpha, "", heavyA), project(projBeta, "", heavyB),
		project(projGamma, "", heavyC))
	e := &endEnv{s: s, h: h, clk: clk, bell: newBell(), book: &endBook{ended: map[model.RunID]bool{}, checked: make(chan model.RunID, 16)},
		drain: drain.New(), log: &lockedBuffer{}}
	s.d.Log = slog.New(slog.NewTextHandler(e.log, nil))
	s.d.InFlight = e.drain
	watching := s.WithEnds(NewEnds(e.book.check, e.bell.changed, s.Leases(), s.d.Log))
	s.d.Ends = watching.d.Ends
	ctx, cancel := context.WithCancel(t.Context())
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		watching.WatchEnds(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-watched
	})
	return e
}

type verifyAnswer struct {
	res faninmcp.VerifyResult
	err error
}

// start runs the tier of id in the background.
func (e *endEnv) start(t *testing.T, id model.RunID) <-chan verifyAnswer {
	t.Helper()
	done := make(chan verifyAnswer, 1)
	go func() {
		res, err := e.s.Run(t.Context(), id, testToken)
		done <- verifyAnswer{res, err}
	}()
	return done
}

// endRun marks id ended in the store and rings the store's change signal.
func (e *endEnv) endRun(id model.RunID) {
	e.book.end(id)
	e.bell.ring()
}

func wantEnded(t *testing.T, a verifyAnswer) {
	t.Helper()
	if !errors.Is(a.err, ErrRunEnded) || !strings.Contains(a.err.Error(), endReason) || a.res.Outcome != "" {
		t.Errorf("Run of an ended run = %+v, %v; want ErrRunEnded naming %q and no outcome", a.res, a.err, endReason)
	}
}

func wantPass(t *testing.T, a verifyAnswer) {
	t.Helper()
	if a.err != nil || a.res.Outcome != faninmcp.OutcomePass {
		t.Errorf("Run of a live run = %+v, %v; want pass", a.res, a.err)
	}
}

// TestVerifyOfEndedRun covers SCENARIOS VF-64: the verify of a run that ended is cancelled at once, waiting for the
// host lease or running its step; the lease goes to the next waiting verify and the drain no longer waits for it.
func TestVerifyOfEndedRun(t *testing.T) {
	t.Run("VF-64_a_running_step_is_killed_and_the_next_waiting_verify_starts", func(t *testing.T) {
		e := newEndEnv(t)
		first := e.start(t, "r1")
		if got := <-e.h.started; got != heavyA.Run {
			t.Fatalf("first step = %q, want %q", got, heavyA.Run)
		}
		second := e.start(t, "r2")
		<-e.clk.armed
		e.endRun("r1")
		if err := <-e.h.kills; err != nil {
			t.Fatalf("kill = %v, want nil", err)
		}
		wantEnded(t, <-first)
		if got := <-e.h.started; got != heavyB.Run {
			t.Fatalf("next step = %q, want %q", got, heavyB.Run)
		}
		if got := e.drain.Verifying(); len(got) != 1 || got[0] != "r2" {
			t.Errorf("drain names %q, want only r2", got)
		}
		close(e.h.releaseCh(heavyB.Run))
		wantPass(t, <-second)
		if !strings.Contains(e.log.String(), CanceledLog) {
			t.Errorf("log = %q, want %q with the reason", e.log.String(), CanceledLog)
		}
	})

	t.Run("VF-64_a_verify_waiting_for_the_lease_leaves_the_queue", func(t *testing.T) {
		e := newEndEnv(t)
		first := e.start(t, "r1")
		<-e.h.started
		second := e.start(t, "r2")
		<-e.clk.armed
		third := e.start(t, "r3")
		<-e.clk.armed
		e.endRun("r2")
		wantEnded(t, <-second)
		close(e.h.releaseCh(heavyA.Run))
		wantPass(t, <-first)
		if got := <-e.h.started; got != heavyC.Run {
			t.Fatalf("step after the live one = %q, want %q of the next waiting run", got, heavyC.Run)
		}
		close(e.h.releaseCh(heavyC.Run))
		wantPass(t, <-third)
	})

	t.Run("VF-64_the_drain_is_ready_once_the_ended_verify_is_cancelled", func(t *testing.T) {
		e := newEndEnv(t)
		first := e.start(t, "r1")
		<-e.h.started
		e.drain.Start()
		if e.drain.On() {
			t.Fatal("the drain began with a verify in flight")
		}
		e.endRun("r1")
		wantEnded(t, <-first)
		if !e.drain.On() || len(e.drain.Verifying()) != 0 {
			t.Errorf("drain on %v, verifying %q; want on with none in flight", e.drain.On(), e.drain.Verifying())
		}
	})

	t.Run("VF-64_a_place_kept_after_busy_is_given_up", func(t *testing.T) {
		e := newEndEnv(t)
		first := e.start(t, "r1")
		<-e.h.started
		second := e.start(t, "r2")
		e.clk.Advance(<-e.clk.armed)
		if a := <-second; a.err != nil || a.res.Outcome != faninmcp.OutcomeBusy {
			t.Fatalf("Run = %+v, %v; want busy", a.res, a.err)
		}
		if got := e.s.d.Leases.kept(); len(got) != 1 || got[0] != "r2" {
			t.Fatalf("kept places = %q, want r2", got)
		}
		e.book.end("r2")
		e.s.d.Ends.sweep(t.Context())
		if got := e.s.d.Leases.kept(); len(got) != 0 {
			t.Errorf("kept places = %q after r2 ended, want none", got)
		}
		close(e.h.releaseCh(heavyA.Run))
		wantPass(t, <-first)
	})
}

// TestVerifyStillNeeded covers SCENARIOS VF-65: a live run keeps its verify, an unreadable end answer cancels
// nothing, and a service that does not watch run ends (the push paths) never cancels.
func TestVerifyStillNeeded(t *testing.T) {
	t.Run("VF-65_an_unreadable_answer_lets_the_verify_finish", func(t *testing.T) {
		e := newEndEnv(t)
		e.book.end("r1")
		e.book.mu.Lock()
		e.book.err = errors.New("store: database is locked")
		e.book.mu.Unlock()
		first := e.start(t, "r1")
		<-e.h.started
		if got := <-e.book.checked; got != "r1" {
			t.Fatalf("checked %q, want r1", got)
		}
		close(e.h.releaseCh(heavyA.Run))
		wantPass(t, <-first)
		te, end := e.s.d.Ends.begin("r1")
		defer end()
		e.s.d.Ends.sweep(t.Context())
		if _, ended := te.ended(); ended || !strings.Contains(e.log.String(), EndUnreadableLog) {
			t.Errorf("ended %v, log = %q; want not ended and %q", ended, e.log.String(), EndUnreadableLog)
		}
	})

	t.Run("VF-65_the_push_paths_never_cancel", func(t *testing.T) {
		e := newEndEnv(t)
		e.s.d.Ends = nil
		e.s.WatchEnds(t.Context())
		first := e.start(t, "r1")
		if got := <-e.h.started; got != heavyA.Run {
			t.Fatalf("step = %q, want the plain step %q", got, heavyA.Run)
		}
		close(e.h.releaseCh(heavyA.Run))
		wantPass(t, <-first)
	})
}

// TestVerifyEndKillFails covers SCENARIOS VF-66: a step that cannot be ended keeps the lease until its process is
// over and a kill finds nothing of it left; the cause is logged and the verify still ends cancelled.
func TestVerifyEndKillFails(t *testing.T) {
	t.Run("VF-66_the_lease_waits_for_the_step_that_could_not_be_ended", testKillFails)
}

func testKillFails(t *testing.T) {
	e := newEndEnv(t)
	e.h.killErr = errors.New("kill: operation not permitted")
	first := e.start(t, "r1")
	<-e.h.started
	second := e.start(t, "r2")
	<-e.clk.armed
	e.endRun("r1")
	if err := <-e.h.kills; err == nil {
		t.Fatal("kill succeeded, want the failure")
	}
	select {
	case got := <-e.h.started:
		t.Fatalf("step %q started while the unkilled step still runs", got)
	default:
	}
	close(e.h.releaseCh(heavyA.Run))
	wantEnded(t, <-first)
	if err := <-e.h.kills; err != nil {
		t.Errorf("kill after the step returned = %v, want nil: nothing of the step is left", err)
	}
	if !strings.Contains(e.log.String(), CannotEndLog) || !strings.Contains(e.log.String(), "operation not permitted") {
		t.Errorf("log = %q, want %q with the cause", e.log.String(), CannotEndLog)
	}
	if got := <-e.h.started; got != heavyB.Run {
		t.Fatalf("next step = %q, want %q", got, heavyB.Run)
	}
	close(e.h.releaseCh(heavyB.Run))
	wantPass(t, <-second)
}

// TestVerifyEndsWatchStops covers SCENARIOS VF-64: the run-end watch ends once the service's stop closes after the
// drain, not before.
func TestVerifyEndsWatchStops(t *testing.T) {
	stop := make(chan struct{})
	e := NewEnds(func(context.Context, model.RunID) (string, bool, error) { return "", false, nil }, newBell().changed,
		NewLeases(), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.Watch(t.Context(), stop)
	}()
	close(stop)
	<-done
}

// TestVerifyStepFilesRemoved covers SCENARIOS VF-66: a watched step stopped by its limit leaves no group file; a
// removal that fails is logged and the step's answer stays the timeout.
func TestVerifyStepFilesRemoved(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "VF-66_a_timed_out_step_has_its_files_removed"},
		{name: "VF-66_a_failed_removal_is_logged", err: errors.New("rm: read-only file system")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndEnv(t)
			e.h.timeout, e.h.cleanErr = true, tc.err
			first := e.start(t, "r1")
			<-e.h.started
			if err := <-e.h.cleans; !errors.Is(err, tc.err) {
				t.Fatalf("clean = %v, want %v", err, tc.err)
			}
			if a := <-first; a.err != nil || a.res.Outcome != faninmcp.OutcomeTimeout {
				t.Errorf("Run = %+v, %v; want the timeout", a.res, a.err)
			}
			if logged := strings.Contains(e.log.String(), CannotCleanLog); logged != (tc.err != nil) {
				t.Errorf("log = %q; want %q logged only for a failed removal", e.log.String(), CannotCleanLog)
			}
		})
	}
}

// TestVerifyEndAndCutInTheLeaseWait covers SCENARIOS VF-64, RP-53 and RP-59: a verify waiting for the host lease tells
// the end of its run from the drain's cut and from its hold: the ended run wins over the cut, the cut over the hold,
// whichever came first.
func TestVerifyEndAndCutInTheLeaseWait(t *testing.T) {
	end := func(t *testing.T, e *endEnv) {
		e.s.d.Ends.mu.Lock()
		defer e.s.d.Ends.mu.Unlock()
		if len(e.s.d.Ends.tiers["r1"]) != 1 {
			t.Errorf("watched tiers of r1 = %d, want 1", len(e.s.d.Ends.tiers["r1"]))
		}
		for tier := range e.s.d.Ends.tiers["r1"] {
			tier.end(endReason)
		}
	}
	held := func(_ *testing.T, e *endEnv) { e.drain.Start() }
	cut := func(t *testing.T, e *endEnv) {
		e.drain.Start()
		if !e.drain.CutHold(e.clk.Now().Add(time.Minute)) {
			t.Error("the hold was not cut")
		}
	}
	type stop = func(*testing.T, *endEnv)
	for _, tc := range []struct {
		name  string
		stops []stop
		want  error
		not   []error
	}{
		{"VF-64_the_run_ended", []stop{end}, ErrRunEnded, []error{drain.ErrDraining}},
		{"RP-59_the_drain_cut_it", []stop{cut}, drain.ErrInterrupted, []error{ErrRunEnded}},
		{"RP-53_the_drain_holds", []stop{held}, drain.ErrDraining, []error{ErrRunEnded, drain.ErrInterrupted}},
		{"VF-64_the_run_ended_then_the_cut", []stop{end, cut}, ErrRunEnded, []error{drain.ErrDraining}},
		{"VF-64_the_cut_then_the_run_ended", []stop{cut, end}, ErrRunEnded, []error{drain.ErrDraining}},
		{"VF-64_the_hold_then_the_run_ended", []stop{held, end}, ErrRunEnded, []error{drain.ErrDraining}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndEnv(t)
			e.drain.WithHoldLimit(e.clk.Manual, func() time.Duration { return time.Minute })
			release, err := e.s.d.Leases.Take(t.Context(), e.clk, "", "holder", testTimeout)
			if err != nil {
				t.Fatal(err)
			}
			waiting := e.start(t, "r1")
			<-e.clk.armed
			e.s.d.Leases.mu.Lock() // the wait cannot return before every stop of the case happened
			for _, s := range tc.stops {
				s(t, e)
			}
			e.s.d.Leases.mu.Unlock()
			a := <-waiting
			if !errors.Is(a.err, tc.want) || a.res.Outcome != "" {
				t.Errorf("Run = %+v, %v; want %v and no outcome", a.res, a.err, tc.want)
			}
			for _, not := range tc.not {
				if errors.Is(a.err, not) {
					t.Errorf("Run = %v, want not %v", a.err, not)
				}
			}
			if logged := strings.Contains(e.log.String(), CanceledLog); logged != errors.Is(tc.want, ErrRunEnded) {
				t.Errorf("log = %q; want %q only for an ended run", e.log.String(), CanceledLog)
			}
			<-e.drain.VerifyIdle()
			release()
			next, err := e.s.d.Leases.Take(t.Context(), e.clk, "", "next", 0)
			if err != nil {
				t.Fatalf("Take after the stopped wait = %v, want the free lease", err)
			}
			next()
		})
	}
}
