package verify

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const flightRun = "r1"

// countingFlight records the runs that began and how often their end was called.
type countingFlight struct {
	began []string
	ended int
	err   error
}

func (c *countingFlight) BeginVerify(run string) (func(), error) {
	if c.err != nil {
		return nil, c.err
	}
	c.began = append(c.began, run)
	return func() { c.ended++ }, nil
}

func (c *countingFlight) Cut() <-chan struct{} { return nil }

// killedRunner is a step whose process runs until its context ends, as the runtime kills it then.
type killedRunner struct {
	started chan struct{}
	gone    chan struct{}
	calls   int
}

func (k *killedRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if len(cmd.Argv) > 2 && (cmd.Argv[2] == killScript || cmd.Argv[2] == cleanScript) {
		return runtime.Result{}, nil
	}
	k.calls++
	close(k.started)
	<-ctx.Done()
	close(k.gone)
	return runtime.Result{}, ctx.Err()
}

// see SCENARIOS RP-59: the hold's limit stops the running step: its process is gone, the call answers
// drain.ErrInterrupted, no later step starts and no outcome is recorded, so nothing counts as a verify failure.
func TestRP59CutStopsTheStep(t *testing.T) {
	runs := runsOf(map[model.RunID]string{flightRun: projAlpha})
	k := &killedRunner{started: make(chan struct{}), gone: make(chan struct{})}
	clk := clock.NewManual(time.Unix(0, 0))
	ds := drain.New().WithHoldLimit(clk, func() time.Duration { return time.Minute })
	s := newService(t, k, clk, runs, project(projAlpha, "", lint, unit))
	s.d.InFlight = ds
	done := make(chan error, 1)
	go func() {
		_, err := s.Run(t.Context(), flightRun, testToken)
		done <- err
	}()
	<-k.started
	ds.Start()
	clk.Advance(time.Minute)
	if !ds.CutHold(clk.Now()) {
		t.Fatal("the hold was not cut")
	}
	<-k.gone
	if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
		t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
	}
	<-ds.VerifyIdle()
	if k.calls != 1 {
		t.Errorf("steps run = %d, want 1: no step starts after the cut", k.calls)
	}
	if diff := cmp.Diff([]string{flightRun + " " + ProgressPrefix + lint.Name}, runs.notes); diff != "" {
		t.Errorf("progress notes (-want +got): want only the step note\n%s", diff)
	}
}

// lateRunner is a step whose process runs until the test releases it, whatever its caller does.
type lateRunner struct{ started, release chan struct{} }

func (l *lateRunner) Run(ctx context.Context, _ runtime.Cmd) (runtime.Result, error) {
	close(l.started)
	<-l.release
	return runtime.Result{}, ctx.Err()
}

// TestVerifyInFlight covers SCENARIOS RP-53, RP-54: a tier counts as in flight from before its first step until
// the last step's process ended, whatever the outcome, and a refused one runs no step.
func TestVerifyInFlight(t *testing.T) {
	runs := func() *fakeRuns { return runsOf(map[model.RunID]string{flightRun: projAlpha}) }
	for _, tc := range []struct {
		name    string
		reply   testutil.Reply
		want    faninmcp.Outcome
		wantErr bool
	}{
		{name: "pass", want: faninmcp.OutcomePass},
		{name: "fail", reply: testutil.Reply{ExitCode: 1}, want: faninmcp.OutcomeFail},
		{name: "timeout", reply: testutil.Reply{Err: runtime.ErrTimeout}, want: faninmcp.OutcomeTimeout},
		{name: "step_cannot_run", reply: testutil.Reply{Err: errors.New("no shell")}, wantErr: true},
	} {
		t.Run("RP-54_ends_once_on_"+tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			r.Expect(sh(lint.Run), tc.reply)
			s, flight := newService(t, r, clock.NewManual(time.Time{}), runs(), project(projAlpha, "", lint)), &countingFlight{}
			s.d.InFlight = flight
			res, err := s.Run(t.Context(), flightRun, testToken)
			if (err != nil) != tc.wantErr || res.Outcome != tc.want {
				t.Fatalf("Run = %+v, %v; want outcome %q, error %v", res, err, tc.want, tc.wantErr)
			}
			if diff := cmp.Diff([]string{flightRun}, flight.began); diff != "" || flight.ended != 1 {
				t.Errorf("ended %d times, want 1; began (-want +got):\n%s", flight.ended, diff)
			}
		})
	}

	t.Run("RP-54_ends_once_on_busy", func(t *testing.T) {
		clk := &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 1)}
		s, flight := newService(t, testutil.NewRecordingRunner(t), clk, runs(), project(projAlpha, "", unit)), &countingFlight{}
		s.d.InFlight = flight
		release, err := s.d.Leases.Take(t.Context(), clk, "", "other", testTimeout)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		go func() { clk.Advance(<-clk.armed) }()
		res, err := s.Run(t.Context(), flightRun, testToken)
		if err != nil || res.Outcome != faninmcp.OutcomeBusy || flight.ended != 1 {
			t.Errorf("Run = %+v, %v, ended %d times; want busy, ended once", res, err, flight.ended)
		}
	})

	t.Run("RP-53_refused_runs_no_step", func(t *testing.T) {
		ds, f := drain.New(), runs()
		if _, err := ds.BeginVerify("other"); err != nil {
			t.Fatal(err)
		}
		ds.Start()
		s := newService(t, testutil.NewRecordingRunner(t), clock.NewManual(time.Time{}), f, project(projAlpha, "", lint))
		s.d.InFlight = ds
		if _, err := s.Run(t.Context(), flightRun, testToken); !errors.Is(err, drain.ErrDraining) {
			t.Errorf("Run in the hold = %v, want drain.ErrDraining", err)
		}
		if len(f.notes) != 0 {
			t.Errorf("progress notes = %q, want none: no step may start", f.notes)
		}
	})

	t.Run("RP-54_a_hung_up_caller_counts_until_its_process_ended", func(t *testing.T) {
		r := &lateRunner{started: make(chan struct{}), release: make(chan struct{})}
		s, ds := newService(t, r, clock.NewManual(time.Time{}), runs(), project(projAlpha, "", lint)), drain.New()
		s.d.InFlight = ds
		ctx, hangUp := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := s.Run(ctx, flightRun, testToken)
			done <- err
		}()
		<-r.started
		ds.Start()
		hangUp()
		if ds.On() || !ds.Draining() {
			t.Error("the drain left the hold while the step's process still ran")
		}
		close(r.release)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Run = %v, want context.Canceled", err)
		}
		if !ds.On() {
			t.Error("the hold did not become the drain when the process ended")
		}
	})

	t.Run("RP-53_a_wrapped_refusal_keeps_its_cause", func(t *testing.T) {
		s := newService(t, testutil.NewRecordingRunner(t), clock.NewManual(time.Time{}), runs(), project(projAlpha, "", lint))
		s.d.InFlight = &countingFlight{err: fmt.Errorf("count: %w", drain.ErrDraining)}
		if _, err := s.Run(t.Context(), flightRun, testToken); !errors.Is(err, drain.ErrDraining) {
			t.Errorf("Run = %v, want drain.ErrDraining", err)
		}
	})
}

// see SCENARIOS RP-59: a heavy step that waits for the host lease when the limit cuts the hold stops waiting and runs
// nothing.
func TestRP59CutEndsTheLeaseWait(t *testing.T) {
	runs := runsOf(map[model.RunID]string{flightRun: projAlpha})
	clk := &signalClock{Manual: clock.NewManual(time.Unix(0, 0)), armed: make(chan time.Duration, 1)}
	ds := drain.New().WithHoldLimit(clk.Manual, func() time.Duration { return time.Minute })
	s := newService(t, testutil.NewRecordingRunner(t), clk, runs, project(projAlpha, "", unit))
	s.d.InFlight = ds
	release, err := s.d.Leases.Take(t.Context(), clk, "", "other", testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := s.Run(t.Context(), flightRun, testToken)
		done <- err
	}()
	<-clk.armed
	ds.Start()
	clk.Advance(time.Minute)
	if !ds.CutHold(clk.Now()) {
		t.Fatal("the hold was not cut")
	}
	if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
		t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
	}
}
