package sched

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

// slowLog times one dispatch phase that takes took and returns the log.
func slowLog(t *testing.T, took time.Duration) string {
	t.Helper()
	clk, logs := clock.NewManual(epoch), &syncBuffer{}
	s := &Scheduler{d: Deps{Clock: clk, Log: slog.New(slog.NewTextHandler(logs, nil))}}
	ran := false
	s.timed(t.Context(), phaseDispatch, func() { ran = true; clk.Advance(took) })
	if !ran {
		t.Error("the timed phase did not run")
	}
	return logs.String()
}

func TestSlowStep(t *testing.T) {
	t.Run("OB-24_a_phase_at_the_threshold_is_logged", func(t *testing.T) {
		if out := slowLog(t, SlowStep); !strings.Contains(out, slowStep) || !strings.Contains(out, "phase="+phaseDispatch) {
			t.Errorf("log = %q, want a slow step warning naming the phase", out)
		}
	})

	t.Run("OB-24_a_faster_phase_is_not_logged", func(t *testing.T) {
		if out := slowLog(t, SlowStep-time.Millisecond); strings.Contains(out, slowStep) {
			t.Errorf("log = %q, want no slow step warning", out)
		}
	})
}
