package drain_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
)

const holdMax = 5 * time.Minute

// limited is a State whose verify hold lasts holdMax on clk.
func limited(clk clock.Clock) *drain.State {
	return drain.New().WithHoldLimit(clk, func() time.Duration { return holdMax })
}

// see SCENARIOS RP-59: the hold ends by the limit with one and with several runs in flight: each run's cut closes,
// the stage is the full drain at once, and a verify that ends later changes nothing.
func TestRP59HoldEndsByTheLimit(t *testing.T) {
	for _, runs := range [][]string{{"r1"}, {"r1", "r2", "r3"}} {
		t.Run(strings.Join(runs, "_"), func(t *testing.T) {
			clk := clock.NewManual(time.Unix(0, 0))
			s := limited(clk)
			ends := make([]func(), 0, len(runs))
			cuts := make([]<-chan struct{}, 0, len(runs))
			for _, r := range runs {
				ends = append(ends, begin(t, s, r))
				cuts = append(cuts, s.Cut())
			}
			s.Start()
			clk.Advance(holdMax - time.Second)
			if s.CutHold(clk.Now()) || closed(cuts[0]) {
				t.Fatal("the hold was cut before verify_hold_max")
			}
			clk.Advance(time.Second)
			if !s.CutHold(clk.Now()) {
				t.Fatal("CutHold at verify_hold_max = false, want the hold cut")
			}
			for i, c := range cuts {
				if !closed(c) {
					t.Errorf("cut of %s is open after the limit", runs[i])
				}
			}
			stage, inFlight := s.Status()
			if stage != drain.StageDraining || !s.On() || !cmp.Equal(inFlight, runs) {
				t.Errorf("after the limit: stage %q, on %v, in flight %v; want the full drain with %v", stage, s.On(),
					inFlight, runs)
			}
			for _, end := range ends {
				end()
			}
			<-s.VerifyIdle()
			if s.CutHold(clk.Now()) || s.Stage() != drain.StageDraining {
				t.Error("a second cut or the last end changed the full drain")
			}
		})
	}
}

// see SCENARIOS RP-59: WatchHold cuts the hold on the clock; it fires also when the clock passed the limit before
// it looked.
func TestRP59WatchHoldCutsOnTheClock(t *testing.T) {
	clk := clock.NewManual(time.Unix(0, 0))
	var buf bytes.Buffer
	s := limited(clk).WithLog(slog.New(slog.NewTextHandler(&buf, nil)))
	begin(t, s, "r1")
	cut := s.Cut()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.WatchHold(ctx) }()
	s.Start()
	clk.Advance(holdMax)
	<-s.Started()
	<-cut
	cancel()
	<-done
	if got := buf.String(); strings.Count(got, drain.HoldCutLog) != 1 || !strings.Contains(got, "r1") {
		t.Errorf("log = %q, want one %q naming r1", got, drain.HoldCutLog)
	}
}

// see SCENARIOS RP-57, RP-59: drain --cancel inside the hold keeps the runs: no cut at the limit, and a new verify
// after the cancel gets a cut that is open.
func TestRP59CancelInTheHoldKeepsTheRuns(t *testing.T) {
	clk := clock.NewManual(time.Unix(0, 0))
	s := limited(clk)
	begin(t, s, "r1")
	cut := s.Cut()
	s.Start()
	if _, err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	clk.Advance(holdMax)
	if s.CutHold(clk.Now()) || closed(cut) || s.Draining() {
		t.Fatal("the limit cut runs after the cancel")
	}
	if !cmp.Equal(s.Verifying(), []string{"r1"}) {
		t.Errorf("in flight = %v, want r1 kept", s.Verifying())
	}
}

// see SCENARIOS RP-59: after a cut and a cancel of the full drain, a new verify run is not cut at once.
func TestRP59CutIsFreshAfterACancel(t *testing.T) {
	clk := clock.NewManual(time.Unix(0, 0))
	s := limited(clk)
	end := begin(t, s, "r1")
	s.Start()
	clk.Advance(holdMax)
	s.CutHold(clk.Now())
	end()
	if _, err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	begin(t, s, "r2")
	if closed(s.Cut()) {
		t.Error("the cut of a verify after the cancel is closed")
	}
}

// see SCENARIOS RP-59: without a limit, and on a nil State, the hold is never cut; ErrInterrupted is an ErrDraining.
func TestRP59NoLimitNoCut(t *testing.T) {
	s := drain.New()
	begin(t, s, "r1")
	s.Start()
	if s.CutHold(time.Unix(1<<40, 0)) || s.Stage() != drain.StageVerifyHold {
		t.Error("a State without a limit cut its hold")
	}
	var nilState *drain.State
	if nilState.CutHold(time.Now()) || nilState.Cut() != nil || nilState.Stage() != drain.StageNone {
		t.Error("a nil State cut a hold")
	}
	nilState.WatchHold(context.Background())
	if !errors.Is(drain.ErrInterrupted, drain.ErrDraining) {
		t.Error("ErrInterrupted is no ErrDraining")
	}
}
