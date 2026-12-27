package verify

import (
	"context"
	"errors"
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

// fmtStep is a second light step after lint.
var fmtStep = config.VerifyStep{Name: "fmt", Run: "make fmt"}

// heldRunner runs each step at once, except block: that one runs until the test sends its exit code, whatever its
// caller's context does. Kill and clean scripts and git reads answer at once; steps lists the steps that ran.
type heldRunner struct {
	mu      sync.Mutex
	block   string
	started chan struct{}
	exit    chan int
	steps   []string
}

func newHeldRunner(block string) *heldRunner {
	return &heldRunner{block: block, started: make(chan struct{}), exit: make(chan int)}
}

func (h *heldRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if len(cmd.Argv) < 3 || cmd.Argv[0] != "sh" || cmd.Argv[2] == killScript || cmd.Argv[2] == cleanScript {
		return runtime.Result{}, nil
	}
	step := cmd.Argv[len(cmd.Argv)-1]
	h.mu.Lock()
	h.steps = append(h.steps, step)
	h.mu.Unlock()
	if step != h.block {
		return runtime.Result{}, nil
	}
	close(h.started)
	if code := <-h.exit; code != 0 {
		return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: code}
	}
	return runtime.Result{}, nil
}

func (h *heldRunner) ran() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.steps...)
}

// TestRP53HoldStartsNoStep covers SCENARIOS RP-53, RP-54: in the hold no step of a tier in flight starts; the step
// that runs ends by itself and keeps its verdict, and the tier's count ends with it.
func TestRP53HoldStartsNoStep(t *testing.T) {
	runs := func() *fakeRuns { return runsOf(map[model.RunID]string{flightRun: projAlpha}) }
	for _, tc := range []struct {
		name    string
		steps   []config.VerifyStep
		exit    int
		want    faninmcp.Outcome
		refused bool
	}{
		{name: "RP-53_a_pass_with_steps_left_is_refused", steps: []config.VerifyStep{lint, fmtStep}, refused: true},
		{name: "RP-54_the_last_step_keeps_its_pass", steps: []config.VerifyStep{lint}, want: faninmcp.OutcomePass},
		{name: "RP-54_a_fail_keeps_its_fail", steps: []config.VerifyStep{lint, fmtStep}, exit: 1,
			want: faninmcp.OutcomeFail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, ds := newHeldRunner(lint.Run), drain.New()
			s := newService(t, r, clock.NewManual(time.Time{}), runs(), project(projAlpha, "", tc.steps...))
			s.d.InFlight = ds
			done := make(chan verifyAnswer, 1)
			go func() {
				res, err := s.Run(t.Context(), flightRun, testToken)
				done <- verifyAnswer{res, err}
			}()
			<-r.started
			if !ds.Start() {
				t.Fatal("Start did not begin the hold")
			}
			r.exit <- tc.exit
			a := <-done
			if tc.refused {
				if !errors.Is(a.err, drain.ErrDraining) {
					t.Errorf("Run = %+v, %v; want drain.ErrDraining", a.res, a.err)
				}
			} else if a.err != nil || a.res.Outcome != tc.want {
				t.Errorf("Run = %+v, %v; want outcome %q", a.res, a.err, tc.want)
			}
			if got := r.ran(); len(got) != 1 {
				t.Errorf("steps run = %q, want only lint", got)
			}
			<-ds.VerifyIdle()
			if !ds.On() {
				t.Error("the hold did not become the full drain when the tier ended")
			}
		})
	}
}

// TestRP53HoldEndsTheLeaseWait covers SCENARIOS RP-53: a heavy step waiting for the host lease is refused at the start
// of the hold and runs nothing; also when the lease is freed at the same moment, it is free afterwards.
func TestRP53HoldEndsTheLeaseWait(t *testing.T) {
	for _, freed := range []bool{false, true} {
		name := "RP-53_lease_held_by_another"
		if freed {
			name = "RP-53_lease_freed_with_the_hold"
		}
		t.Run(name, func(t *testing.T) {
			clk := &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 4)}
			r, ds := newHeldRunner(""), drain.New()
			s := newService(t, r, clk, runsOf(map[model.RunID]string{flightRun: projAlpha}), project(projAlpha, "", unit))
			s.d.InFlight = ds
			release, err := s.d.Leases.Take(t.Context(), clk, "", "other", testTimeout)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan verifyAnswer, 1)
			go func() {
				res, err := s.Run(t.Context(), flightRun, testToken)
				done <- verifyAnswer{res, err}
			}()
			<-clk.armed
			s.d.Leases.mu.Lock() // the wait sees the hold and the freed lease at once
			ds.Start()
			s.d.Leases.mu.Unlock()
			if freed {
				release()
			}
			a := <-done
			if !errors.Is(a.err, drain.ErrDraining) || a.res.Outcome != "" {
				t.Errorf("Run = %+v, %v; want drain.ErrDraining and no outcome", a.res, a.err)
			}
			if got := r.ran(); len(got) != 0 {
				t.Errorf("steps run = %q, want none", got)
			}
			if !freed {
				release()
			}
			next, err := s.d.Leases.Take(t.Context(), clk, "", "next", 0)
			if err != nil {
				t.Fatalf("Take after the refused wait = %v, want the free lease", err)
			}
			next()
		})
	}
}
