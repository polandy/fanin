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

// limited is a State whose verify hold is cut after holdMax on clk.
func limited(clk clock.Clock) *drain.State {
	return drain.New().WithHoldLimit(clk, func() time.Duration { return holdMax })
}

// TestRP59CutOnlyAsks covers SCENARIOS RP-59: at the limit the cut of each run in flight closes and nothing else
// changes: the stage stays verify_hold and the runs stay counted until they end, then the hold becomes the full drain.
func TestRP59CutOnlyAsks(t *testing.T) {
	for _, runs := range [][]string{{"r1"}, {"r1", "r2", "r3"}} {
		t.Run(strings.Join(runs, "_"), func(t *testing.T) {
			clk := clock.NewManual(time.Unix(0, 0))
			s := limited(clk)
			ends := make([]func(), 0, len(runs))
			for _, r := range runs {
				ends = append(ends, begin(t, s, r))
			}
			cut := s.Cut()
			s.Start()
			if !closed(s.Held()) || closed(cut) {
				t.Fatal("at the start of the hold: want Held closed and Cut open")
			}
			clk.Advance(holdMax - time.Second)
			if s.CutHold(clk.Now()) || closed(cut) {
				t.Fatal("the hold was cut before verify_hold_max")
			}
			clk.Advance(time.Second)
			if !s.CutHold(clk.Now()) || !closed(cut) {
				t.Fatal("the hold was not cut at verify_hold_max")
			}
			if s.CutHold(clk.Now()) {
				t.Error("a second CutHold cut again")
			}
			stage, inFlight := s.Status()
			if stage != drain.StageVerifyHold || s.On() || !cmp.Equal(inFlight, runs) {
				t.Errorf("after the cut: stage %q, on %v, in flight %v; want verify_hold with %v", stage, s.On(),
					inFlight, runs)
			}
			for _, end := range ends {
				end()
			}
			<-s.VerifyIdle()
			if stage, _ := s.Status(); stage != drain.StageDraining {
				t.Errorf("after the last end: stage %q, want draining", stage)
			}
		})
	}
}

// TestRP59WatchHoldCutsOnTheClock covers SCENARIOS RP-59: WatchHold cuts the hold on the clock once and logs it with
// the runs; the stage stays verify_hold.
func TestRP59WatchHoldCutsOnTheClock(t *testing.T) {
	clk := clock.NewManual(time.Unix(0, 0))
	var buf bytes.Buffer
	s := limited(clk).WithLog(slog.New(slog.NewTextHandler(&buf, nil)))
	end := begin(t, s, "r1")
	cut := s.Cut()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.WatchHold(ctx) }()
	s.Start()
	clk.Advance(holdMax)
	<-cut
	if stage, _ := s.Status(); stage != drain.StageVerifyHold {
		t.Errorf("stage after the cut = %q, want verify_hold", stage)
	}
	end()
	<-s.Started()
	cancel()
	<-done
	if got := buf.String(); strings.Count(got, drain.HoldCutLog) != 1 || !strings.Contains(got, "r1") {
		t.Errorf("log = %q, want one %q naming r1", got, drain.HoldCutLog)
	}
}

// TestRP59CancelGivesFreshChannels covers SCENARIOS RP-57, RP-59: a cancel inside the hold cuts nothing at the limit;
// a cancel after a cut gives the next verify an open Held and Cut.
func TestRP59CancelGivesFreshChannels(t *testing.T) {
	t.Run("RP-57_cancel_in_the_hold", func(t *testing.T) {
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
	})
	t.Run("RP-59_cancel_after_the_cut", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		s := limited(clk)
		end := begin(t, s, "r1")
		s.Start()
		clk.Advance(holdMax)
		s.CutHold(clk.Now())
		if _, err := s.Cancel(); err != nil {
			t.Fatal(err)
		}
		end()
		begin(t, s, "r2")
		if closed(s.Held()) || closed(s.Cut()) {
			t.Error("Held or Cut of a verify after the cancel is closed")
		}
	})
}

// TestRP59NoLimitNoCut covers SCENARIOS RP-59: without a limit, and on a nil State, the hold is never cut;
// ErrInterrupted is an ErrDraining.
func TestRP59NoLimitNoCut(t *testing.T) {
	s := drain.New()
	begin(t, s, "r1")
	s.Start()
	if s.CutHold(time.Unix(1<<40, 0)) || closed(s.Cut()) {
		t.Error("a State without a limit cut its hold")
	}
	var nilState *drain.State
	if nilState.CutHold(time.Now()) || nilState.Cut() != nil {
		t.Error("a nil State cut a hold")
	}
	nilState.WatchHold(context.Background())
	s.WatchHold(context.Background())
	if !errors.Is(drain.ErrInterrupted, drain.ErrDraining) {
		t.Error("ErrInterrupted is no ErrDraining")
	}
}

