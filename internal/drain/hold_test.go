package drain_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/drain"
)

// begin counts a verify of run and fails the test when it is refused.
func begin(t *testing.T, s *drain.State, run string) (end func()) {
	t.Helper()
	end, err := s.BeginVerify(run)
	if err != nil {
		t.Fatalf("BeginVerify %s = %v, want it counted", run, err)
	}
	return end
}

// closed reports whether c is closed.
func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// see SCENARIOS RP-53, RP-54, RP-55, RP-57
func TestStages(t *testing.T) {
	for _, tc := range []struct {
		name     string
		do       func(t *testing.T, s *drain.State)
		stage    drain.Stage
		draining bool
		on       bool
		refused  bool
	}{
		{name: "RP-55_a_new_state_has_no_stage", do: func(*testing.T, *drain.State) {}},
		{name: "RP-53_start_with_a_verify_in_flight_holds",
			do:    func(t *testing.T, s *drain.State) { begin(t, s, "r1"); s.Start() },
			stage: drain.StageVerifyHold, draining: true, refused: true},
		{name: "RP-54_one_of_two_verifies_ended_still_holds",
			do: func(t *testing.T, s *drain.State) {
				end := begin(t, s, "r1")
				begin(t, s, "r2")
				s.Start()
				end()
				end()
			},
			stage: drain.StageVerifyHold, draining: true, refused: true},
		{name: "RP-54_two_verifies_of_one_run_are_two",
			do:    func(t *testing.T, s *drain.State) { end := begin(t, s, "r1"); begin(t, s, "r1"); s.Start(); end() },
			stage: drain.StageVerifyHold, draining: true, refused: true},
		{name: "RP-54_the_last_end_is_the_full_drain",
			do:    func(t *testing.T, s *drain.State) { end := begin(t, s, "r1"); s.Start(); end() },
			stage: drain.StageDraining, draining: true, on: true, refused: true},
		{name: "RP-55_start_without_a_verify_is_the_full_drain",
			do:    func(_ *testing.T, s *drain.State) { s.Start() },
			stage: drain.StageDraining, draining: true, on: true, refused: true},
		{name: "RP-55_start_after_the_verifies_ended_is_the_full_drain",
			do:    func(t *testing.T, s *drain.State) { begin(t, s, "r1")(); s.Start() },
			stage: drain.StageDraining, draining: true, on: true, refused: true},
		{name: "RP-57_stop_with_a_verify_in_flight_is_the_full_drain",
			do:    func(t *testing.T, s *drain.State) { begin(t, s, "r1"); s.Stop() },
			stage: drain.StageDraining, draining: true, on: true, refused: true},
		{name: "RP-57_stop_in_the_hold_is_the_full_drain",
			do:    func(t *testing.T, s *drain.State) { begin(t, s, "r1"); s.Start(); s.Stop() },
			stage: drain.StageDraining, draining: true, on: true, refused: true},
		{name: "RP-57_cancel_in_the_hold_ends_it",
			do: func(t *testing.T, s *drain.State) {
				begin(t, s, "r1")
				s.Start()
				if was, err := s.Cancel(); err != nil || !was {
					t.Errorf("Cancel in the hold = %v, %v; want true, nil", was, err)
				}
			}},
		{name: "RP-57_a_verify_that_ends_after_the_cancel_starts_no_drain",
			do: func(t *testing.T, s *drain.State) {
				end := begin(t, s, "r1")
				s.Start()
				if _, err := s.Cancel(); err != nil {
					t.Error(err)
				}
				end()
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := drain.New()
			tc.do(t, s)
			if got, _ := s.Status(); got != tc.stage {
				t.Errorf("stage = %q, want %q", got, tc.stage)
			}
			if s.Draining() != tc.draining || s.On() != tc.on || closed(s.Started()) != tc.on {
				t.Errorf("Draining = %v, On = %v, Started closed = %v; want %v, %v, %v",
					s.Draining(), s.On(), closed(s.Started()), tc.draining, tc.on, tc.on)
			}
			end, err := s.BeginVerify("new")
			if refused := errors.Is(err, drain.ErrDraining); refused != tc.refused || (end == nil) != tc.refused {
				t.Errorf("BeginVerify = %v, want refused %v", err, tc.refused)
			}
		})
	}
}

// see SCENARIOS RP-53: a second Start in the hold changes nothing, and Status names the runs with the stage.
func TestHoldIsEnteredOnce(t *testing.T) {
	s := drain.New()
	begin(t, s, "r2")
	begin(t, s, "r1")
	if !s.Start() || s.Start() {
		t.Error("Start in the hold began a drain twice")
	}
	stage, runs := s.Status()
	if diff := cmp.Diff([]string{"r1", "r2"}, runs); diff != "" || stage != drain.StageVerifyHold {
		t.Errorf("stage %q, runs (-want +got):\n%s", stage, diff)
	}
}

// see SCENARIOS RP-57: after a stop in the hold a cancel is refused, and the verify's end changes nothing.
func TestStopInTheHoldCannotBeCanceled(t *testing.T) {
	s := drain.New()
	end := begin(t, s, "r1")
	s.Start()
	s.Stop()
	if was, err := s.Cancel(); was || !errors.Is(err, drain.ErrStopping) {
		t.Errorf("Cancel after a stop in the hold = %v, %v; want false, ErrStopping", was, err)
	}
	end()
	<-s.VerifyIdle()
	if !s.On() || !closed(s.Stopping()) {
		t.Error("the stop did not outlast the verify")
	}
}

// see SCENARIOS RP-53: a nil State never holds.
func TestNilStateNeverHolds(t *testing.T) {
	var s *drain.State
	end := begin(t, s, "r1")
	s.Start()
	if stage, runs := s.Status(); stage != drain.StageNone || runs == nil || len(runs) != 0 || s.Draining() {
		t.Errorf("nil State: stage %q, runs %v, Draining %v", stage, runs, s.Draining())
	}
	end()
	begin(t, s, "r2")()
	if s.WithLog(slog.New(slog.DiscardHandler)) != nil {
		t.Error("WithLog of a nil State is not nil")
	}
}

// see SCENARIOS RP-54: a verify that begins while the last one ends is counted before the switch or refused, never
// admitted after it.
func TestBeginRacesTheLastEnd(t *testing.T) {
	const rounds = 500
	for range rounds {
		s := drain.New()
		last := begin(t, s, "r1")
		var (
			wg      sync.WaitGroup
			end     func()
			err     error
			release = make(chan struct{})
		)
		wg.Add(3)
		go func() { defer wg.Done(); <-release; s.Start() }()
		go func() { defer wg.Done(); <-release; last() }()
		go func() { defer wg.Done(); <-release; end, err = s.BeginVerify("r2") }()
		close(release)
		wg.Wait()
		stage, runs := s.Status()
		switch {
		case err == nil:
			if stage != drain.StageVerifyHold || !cmp.Equal(runs, []string{"r2"}) {
				t.Fatalf("admitted verify: stage %q, runs %v; want the hold on r2", stage, runs)
			}
			end()
		case !errors.Is(err, drain.ErrDraining):
			t.Fatalf("BeginVerify = %v, want ErrDraining", err)
		}
		if stage, runs := s.Status(); stage != drain.StageDraining || len(runs) != 0 {
			t.Fatalf("after the last end: stage %q, runs %v; want the full drain", stage, runs)
		}
	}
}

// see SCENARIOS RP-53, RP-54: the log names the hold with its count and the switch, once each.
func TestHoldIsLogged(t *testing.T) {
	var buf bytes.Buffer
	s := drain.New().WithLog(slog.New(slog.NewTextHandler(&buf, nil)))
	first, second := begin(t, s, "r1"), begin(t, s, "r2")
	s.Start()
	s.Start()
	if got := buf.String(); strings.Count(got, drain.HoldLog) != 1 || !strings.Contains(got, "count=2") {
		t.Errorf("log in the hold = %q, want one %q with count=2", got, drain.HoldLog)
	}
	first()
	if got := buf.String(); strings.Contains(got, drain.HoldEndedLog) {
		t.Errorf("log with a verify left = %q, want no %q", got, drain.HoldEndedLog)
	}
	second()
	if got := buf.String(); strings.Count(got, drain.HoldEndedLog) != 1 {
		t.Errorf("log after the last verify = %q, want one %q", got, drain.HoldEndedLog)
	}
}

// TestRP53HeldClosesAtTheHold covers SCENARIOS RP-53, RP-57: Held closes when the hold begins, stays closed into the
// full drain, and a cancel gives the next verify an open one; a nil State's Held is nil.
func TestRP53HeldClosesAtTheHold(t *testing.T) {
	s := drain.New()
	end := begin(t, s, "r1")
	held := s.Held()
	if closed(held) {
		t.Fatal("Held is closed before a drain")
	}
	s.Start()
	if !closed(held) || !closed(s.Held()) {
		t.Fatal("Held is open in the hold")
	}
	end()
	<-s.Started()
	if !closed(s.Held()) {
		t.Error("Held is open in the full drain that followed the hold")
	}
	if _, err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	begin(t, s, "r2")
	if closed(s.Held()) {
		t.Error("Held of a verify after the cancel is closed")
	}
	var nilState *drain.State
	if nilState.Held() != nil {
		t.Error("a nil State has a Held channel")
	}
}
