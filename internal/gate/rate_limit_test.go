package gate_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// limitedAt is a forge rate limit that lifts after d from start.
func limitedAt(d time.Duration) error {
	return &forge.RateLimitedError{Until: start.Add(d), Detail: "API rate limit already exceeded"}
}

// see SCENARIOS GH-94
func TestGateRateLimit(t *testing.T) {
	t.Run("GH-94_a_rate_limited_status_read_waits_for_the_reset_plus_margin_and_reads_again", func(t *testing.T) {
		f := &fakeForge{reads: []read{{err: limitedAt(5 * time.Minute)}, {pr: openPR()}}}
		step, armed := drive(t, f, limits(), githubTarget())
		if step.Err != nil || step.Result.Verdict != gate.Green {
			t.Fatalf("final %+v err %v, want GREEN after the reset", step.Result, step.Err)
		}
		if len(armed) != 1 || armed[0].Kind != gate.TimerRetry {
			t.Fatalf("timers = %v, want one gate_retry", kinds(armed))
		}
		if want := start.Add(5*time.Minute + gate.RateLimitMargin); !armed[0].DueAt.Equal(want) {
			t.Errorf("retry due %s, want the reset plus the margin %s", armed[0].DueAt, want)
		}
		if step.State.RateLimits != 0 || step.State.ReadErrors != 0 {
			t.Errorf("state %+v, want the rate limit count cleared and no read error counted", step.State)
		}
	})

	t.Run("GH-94_a_rate_limited_files_read_waits_for_the_reset", func(t *testing.T) {
		f := answer(openPR())
		f.filesErr = limitedAt(2 * time.Minute)
		clk := clock.NewManual(start)
		w := gate.NewWatcher(&patchForge{fakeForge: f}, clk, limits(), project, taskID, guarded(githubTarget()))
		timers := &fakeTimers{}
		step, err := w.Turn(context.Background(), timers, gate.State{})
		if err != nil || step.Final {
			t.Fatalf("Turn = %+v, %v, want a retry timer", step, err)
		}
		if want := start.Add(2*time.Minute + gate.RateLimitMargin); !step.Timer.DueAt.Equal(want) {
			t.Errorf("retry due %s, want %s", step.Timer.DueAt, want)
		}
		if !step.RateLimitedUntil.Equal(start.Add(2 * time.Minute)) {
			t.Errorf("rate limited until %s, want the reset", step.RateLimitedUntil)
		}
		f.filesErr = nil
		clk.Advance(step.Timer.DueAt.Sub(clk.Now()))
		step, err = w.Turn(context.Background(), timers, step.State)
		if err != nil || !step.Final || step.Err != nil {
			t.Fatalf("Turn after the reset = %+v, %v, want a final answer", step, err)
		}
	})

	t.Run("GH-94_a_reset_in_the_past_waits_the_default", func(t *testing.T) {
		f := &fakeForge{reads: []read{{err: limitedAt(-time.Minute)}, {pr: openPR()}}}
		_, armed := drive(t, f, limits(), githubTarget())
		if want := start.Add(forge.RateLimitDefaultWait + gate.RateLimitMargin); len(armed) != 1 || !armed[0].DueAt.Equal(want) {
			t.Errorf("timers %v, want one retry at %s", armed, want)
		}
	})

	t.Run("GH-94_a_limit_past_the_configured_resets_ends_the_gate_with_the_count", func(t *testing.T) {
		lim := limits()
		lim.RateLimitResets = 3
		f := failing(limitedAt(time.Minute))
		clk := clock.NewManual(start)
		w := gate.NewWatcher(f, clk, lim, project, taskID, githubTarget())
		var st gate.State
		for i := 1; i <= 3; i++ {
			step, err := w.Turn(context.Background(), &fakeTimers{}, st)
			if err != nil || step.Final || step.State.RateLimits != i {
				t.Fatalf("turn %d = %+v, %v, want a retry with %d rate limits", i, step, err, i)
			}
			st = step.State
			f.reads = []read{{err: &forge.RateLimitedError{Until: step.Timer.DueAt.Add(time.Minute), Detail: "again"}}}
			clk.Advance(step.Timer.DueAt.Sub(clk.Now()))
		}
		step, err := w.Turn(context.Background(), &fakeTimers{}, st)
		if err != nil || !step.Final || !errors.Is(step.Err, gate.ErrUnreachable) || !errors.Is(step.Err, forge.ErrRateLimited) {
			t.Fatalf("turn 4 = %+v, %v, want final gate unreachable wrapping the rate limit", step, err)
		}
		if !strings.Contains(step.Err.Error(), "3 consecutive") || !strings.Contains(step.Err.Error(), "gate.rate_limit_resets") {
			t.Errorf("err = %q, want the count and the config key", step.Err)
		}
	})

	for _, tc := range []struct {
		name  string
		known bool
	}{
		{"GH-94_four_known_resets_in_a_row_do_not_end_the_gate", true},
		{"GH-94_four_guessed_resets_end_it", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clk := clock.NewManual(start)
			f := &fakeForge{}
			w := gate.NewWatcher(f, clk, limits(), project, taskID, githubTarget())
			var st gate.State
			var step gate.Step
			for i := 1; i <= 4 && !step.Final; i++ {
				reset := clk.Now().Add(50 * time.Minute)
				f.reads = []read{{err: &forge.RateLimitedError{Until: reset, Known: tc.known, Detail: "quota"}}}
				var err error
				if step, err = w.Turn(context.Background(), &fakeTimers{}, st); err != nil {
					t.Fatalf("turn %d: %v", i, err)
				}
				if step.Final {
					continue
				}
				if !step.RateLimitedUntil.Equal(reset) || !step.Timer.DueAt.Equal(reset.Add(gate.RateLimitMargin)) {
					t.Fatalf("turn %d waits until %s, timer %s; want the reset %s", i, step.RateLimitedUntil,
						step.Timer.DueAt, reset)
				}
				st = step.State
				clk.Advance(step.Timer.DueAt.Sub(clk.Now()))
			}
			if tc.known && (step.Final || st.RateLimits != 0) {
				t.Errorf("step %+v with %d counted, want a fourth wait and nothing counted", step, st.RateLimits)
			}
			if !tc.known && (!errors.Is(step.Err, gate.ErrUnreachable) || st.RateLimits != 3) {
				t.Errorf("step %+v with %d counted, want gate unreachable after 3", step, st.RateLimits)
			}
		})
	}

	knownTurn := func(t *testing.T, w *gate.Watcher, clk *clock.Manual, f *fakeForge, st gate.State,
		wait time.Duration) gate.Step {
		t.Helper()
		reset := clk.Now().Add(wait - gate.RateLimitMargin)
		f.reads = []read{{err: &forge.RateLimitedError{Until: reset, Known: true, Detail: "quota"}}}
		step, err := w.Turn(context.Background(), &fakeTimers{}, st)
		if err != nil {
			t.Fatalf("turn at %s: %v", clk.Now(), err)
		}
		if !step.Final {
			clk.Advance(step.Timer.DueAt.Sub(clk.Now()))
		}
		return step
	}
	const knownBound = 6 * time.Hour

	t.Run("GH-94_known_resets_in_a_row_end_the_gate_once_they_last_the_bound", func(t *testing.T) {
		clk := clock.NewManual(start)
		f := &fakeForge{}
		w := gate.NewWatcher(f, clk, limits(), project, taskID, githubTarget())
		var st gate.State
		for _, wait := range []time.Duration{time.Hour, time.Hour, time.Hour, time.Hour, time.Hour, time.Hour - time.Second,
			time.Second + gate.RateLimitMargin} {
			step := knownTurn(t, w, clk, f, st, wait)
			if step.Final {
				t.Fatalf("final after %s: %v, want a wait below %s", clk.Now().Sub(start), step.Err, knownBound)
			}
			// A restart restores the state from its JSON.
			raw, err := json.Marshal(step.State)
			if err != nil {
				t.Fatal(err)
			}
			st = gate.State{}
			if err := json.Unmarshal(raw, &st); err != nil {
				t.Fatal(err)
			}
		}
		step := knownTurn(t, w, clk, f, st, time.Hour)
		if !step.Final || !errors.Is(step.Err, gate.ErrUnreachable) || !errors.Is(step.Err, forge.ErrRateLimited) {
			t.Fatalf("step %+v after %s, want gate unreachable by the rate limit", step, clk.Now().Sub(start))
		}
		if step.State.RateLimits != 0 {
			t.Errorf("%d counted, want no known reset counted", step.State.RateLimits)
		}
	})

	t.Run("GH-94_a_good_read_clears_the_time_of_known_resets", func(t *testing.T) {
		clk := clock.NewManual(start)
		f := &fakeForge{}
		w := gate.NewWatcher(f, clk, limits(), project, taskID, githubTarget())
		step := knownTurn(t, w, clk, f, gate.State{}, time.Hour)
		f.reads = []read{{pr: pendingPR(check("ci", forge.CheckPending, 0), review(forge.CheckSuccess, 1, ""))}}
		step, err := w.Turn(context.Background(), &fakeTimers{}, step.State)
		if err != nil || step.Final {
			t.Fatalf("good read = %+v, %v, want a wait on the pending check", step, err)
		}
		clk.Advance(step.Timer.DueAt.Sub(clk.Now()))
		for clk.Now().Before(start.Add(knownBound + 30*time.Minute)) {
			if step = knownTurn(t, w, clk, f, step.State, time.Hour); step.Final {
				t.Fatalf("final after %s: %v, want the good read to restart the bound", clk.Now().Sub(start), step.Err)
			}
		}
	})

	t.Run("GH-94_a_good_read_between_limits_restarts_the_count", func(t *testing.T) {
		running := pendingPR(check("ci", forge.CheckPending, 0), review(forge.CheckSuccess, 1, ""))
		f := &fakeForge{reads: []read{{err: limitedAt(time.Minute)}, {pr: running}, {err: limitedAt(20 * time.Minute)},
			{pr: openPR()}}}
		lim := limits()
		lim.RateLimitResets = 1
		step, _ := drive(t, f, lim, githubTarget())
		if step.Err != nil || step.Result.Verdict != gate.Green {
			t.Fatalf("final %+v err %v, want GREEN: the good read cleared the first limit", step.Result, step.Err)
		}
	})
}
