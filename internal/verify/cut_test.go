package verify

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// cutLimit is the verify hold's limit in the cut tests.
const cutLimit = time.Minute

// cutEnv is an endEnv whose drain cuts its hold after cutLimit.
func cutEnv(t *testing.T) *endEnv {
	t.Helper()
	e := newEndEnv(t)
	e.drain.WithHoldLimit(e.clk.Manual, func() time.Duration { return cutLimit })
	return e
}

// cut begins the hold and cuts it at its limit.
func (e *endEnv) cut(t *testing.T) {
	t.Helper()
	e.drain.Start()
	if !e.drain.CutHold(e.clk.Now().Add(cutLimit)) {
		t.Fatal("the hold was not cut at its limit")
	}
}

// outcomeNoted reports whether a verify outcome was sent as progress.
func outcomeNoted(f *fakeRuns) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.attrs, func(a model.Attrs) bool { return a[model.AttrVerifyOutcome] != "" })
}

// TestRP59CutKillsTheStepOnItsHost covers SCENARIOS RP-59: the cut runs the kill script once on the step's host and
// the call answers drain.ErrInterrupted only after the step's command returned; nothing is recorded, no step follows.
func TestRP59CutKillsTheStepOnItsHost(t *testing.T) {
	e := cutEnv(t)
	waiting := e.start(t, "r1")
	if got := <-e.h.started; got != heavyA.Run {
		t.Fatalf("started %q, want %q", got, heavyA.Run)
	}
	e.cut(t)
	if err := <-e.h.kills; err != nil {
		t.Fatalf("kill = %v, want it run", err)
	}
	a := <-waiting
	if !errors.Is(a.err, drain.ErrInterrupted) || errors.Is(a.err, ErrRunEnded) || a.res.Outcome != "" {
		t.Errorf("Run = %+v, %v; want drain.ErrInterrupted and no outcome", a.res, a.err)
	}
	if len(e.h.kills) != 0 || len(e.h.started) != 0 || len(e.h.cleans) != 0 {
		t.Errorf("kills %d, steps started %d, cleans %d after the call; want none", len(e.h.kills), len(e.h.started),
			len(e.h.cleans))
	}
	if outcomeNoted(e.s.d.Runs.(*fakeRuns)) {
		t.Error("an outcome was noted for the cut tier")
	}
	if strings.Contains(e.log.String(), CannotCutLog) || strings.Contains(e.log.String(), CanceledLog) {
		t.Errorf("log = %q, want no failed kill and no cancel", e.log.String())
	}
	<-e.drain.VerifyIdle()
	next, err := e.s.d.Leases.Take(t.Context(), e.clk, "", "next", 0)
	if err != nil {
		t.Fatalf("Take after the cut = %v, want the free lease", err)
	}
	next()
}

// TestRP59FailedCutKillKeepsTheHold covers SCENARIOS RP-59: a kill that fails is logged and changes nothing else: the
// call stays in flight, the drain still counts it and the lease stays held, until the step's command returned.
func TestRP59FailedCutKillKeepsTheHold(t *testing.T) {
	e := cutEnv(t)
	e.h.killErr = errors.New("ssh: connection refused")
	waiting := e.start(t, "r1")
	<-e.h.started
	e.cut(t)
	if err := <-e.h.kills; err == nil {
		t.Fatal("kill = nil, want the failure")
	}
	select {
	case a := <-waiting:
		t.Fatalf("Run returned %+v, %v after the failed kill; want it in flight", a.res, a.err)
	default:
	}
	if got := e.drain.Verifying(); !slices.Equal(got, []string{"r1"}) {
		t.Errorf("Verifying = %v, want r1", got)
	}
	var busy *BusyError
	if _, err := e.s.d.Leases.Take(t.Context(), e.clk, "", "other", 0); !errors.As(err, &busy) {
		t.Errorf("Take for another owner = %v, want busy", err)
	}
	close(e.h.releaseCh(heavyA.Run))
	a := <-waiting
	if !errors.Is(a.err, drain.ErrInterrupted) || a.res.Outcome != "" {
		t.Errorf("Run = %+v, %v; want drain.ErrInterrupted", a.res, a.err)
	}
	if !strings.Contains(e.log.String(), CannotCutLog) || strings.Contains(e.log.String(), CannotEndLog) {
		t.Errorf("log = %q, want %q and not %q", e.log.String(), CannotCutLog, CannotEndLog)
	}
	<-e.drain.VerifyIdle()
	next, err := e.s.d.Leases.Take(t.Context(), e.clk, "", "next", 0)
	if err != nil {
		t.Fatalf("Take after the step returned = %v, want the free lease", err)
	}
	next()
}

// startRunner is a host whose wrapper waits for the test before it looks for the cancel marker; the kill script finds
// no group file, leaves the marker and answers 0.
type startRunner struct {
	mu      sync.Mutex
	entered chan struct{}
	gate    chan struct{}
	kills   chan struct{}
	marker  map[string]bool
	ran     bool
	cleaned bool
}

func (s *startRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if len(cmd.Argv) < 4 || cmd.Argv[0] != "sh" {
		return runtime.Result{}, nil
	}
	switch cmd.Argv[2] {
	case killScript:
		s.mu.Lock()
		s.marker[cmd.Argv[5]] = true
		s.mu.Unlock()
		close(s.kills)
	case cleanScript:
		s.mu.Lock()
		s.cleaned = true
		s.mu.Unlock()
	case wrapScript:
		close(s.entered)
		<-s.gate
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.marker[cmd.Argv[5]] {
			return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 125}
		}
		s.ran = true
	}
	return runtime.Result{}, nil
}

// TestRP59CutWhileTheStepStarts covers SCENARIOS RP-59, VF-65: a cut before the wrapper wrote its group file leaves the
// marker; the wrapper then exits without the step, and the call answers drain.ErrInterrupted.
func TestRP59CutWhileTheStepStarts(t *testing.T) {
	h := &startRunner{entered: make(chan struct{}), gate: make(chan struct{}), kills: make(chan struct{}),
		marker: map[string]bool{}}
	clk := &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 4)}
	ds := drain.New().WithHoldLimit(clk.Manual, func() time.Duration { return cutLimit })
	s := newService(t, h, clk, runsOf(map[model.RunID]string{"r1": projAlpha}), project(projAlpha, "", heavyA))
	s.d.InFlight = ds
	done := make(chan verifyAnswer, 1)
	go func() {
		res, err := s.Run(t.Context(), "r1", testToken)
		done <- verifyAnswer{res, err}
	}()
	<-h.entered
	ds.Start()
	if !ds.CutHold(clk.Now().Add(cutLimit)) {
		t.Fatal("the hold was not cut")
	}
	<-h.kills
	close(h.gate)
	a := <-done
	if !errors.Is(a.err, drain.ErrInterrupted) {
		t.Errorf("Run = %+v, %v; want drain.ErrInterrupted", a.res, a.err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ran || h.cleaned {
		t.Errorf("step ran %v, files cleaned %v; want neither: the wrapper removes its marker", h.ran, h.cleaned)
	}
}
