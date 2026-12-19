package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// holdEnd is when the scripted rate limit and its margin are over.
const holdEnd = resetIn + gate.RateLimitMargin

// rateConfig is mergeConfig whose gate waits out resets rate limit resets in a row.
func rateConfig(resets int) config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Gate.RateLimitResets = resets
	return cfg
}

// limitedGate scripts a head read that passes and then reads that fail with a rate limit lifting resetIn after the epoch.
func limitedGate(r *mergeRig) {
	reads := make([]forge.PR, 8)
	errs := make([]error, len(reads))
	for i := range reads {
		reads[i] = greenPR()
	}
	for i := 1; i < len(errs); i++ {
		errs[i] = limited(resetIn)
	}
	r.f.prs, r.f.errs = reads, errs
}

// see SCENARIOS GH-94, GH-95
func TestGateRateLimitHold(t *testing.T) {
	t.Run("GH-94_a_rate_limited_gate_read_keeps_the_task_gating_and_reads_again_after_the_reset", func(t *testing.T) {
		r := prRig(t, rateConfig(3))
		limitedGate(r)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(func() bool { return r.timers("a1")[gate.TimerRetry].Equal(epoch.Add(holdEnd)) })
		if got := r.task("a1").State; got != model.TaskGating {
			t.Fatalf("task state = %s while rate limited, want %s", got, model.TaskGating)
		}
		rec, ok, err := r.st.GateRecord(t.Context(), "a1")
		if err != nil || !ok || !strings.Contains(rec.Reading.Error, "rate limited until") {
			t.Errorf("gate record = %+v, %v, %v, want an unreadable reading naming the reset", rec.Reading, ok, err)
		}
		r.f.answer(greenPR())
		r.advance(holdEnd)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task state = %s after the reset, want the gate to go on", got)
		}
	})

	t.Run("GH-95_the_hold_starts_and_lifts_with_one_event_each", func(t *testing.T) {
		r := prRig(t, rateConfig(3))
		limitedGate(r)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.hasEvent("a1", model.EventForgeHoldStarted))
		r.f.answer(greenPR())
		r.advance(holdEnd)
		r.until(r.hasEvent("a1", model.EventForgeHoldLifted))
		for _, typ := range []model.EventType{model.EventForgeHoldStarted, model.EventForgeHoldLifted} {
			if evs := r.events("a1", typ); len(evs) != 1 {
				t.Errorf("%s events = %v, want exactly one", typ, evs)
			}
		}
	})

	t.Run("GH-95_a_second_task_makes_no_forge_call_while_the_account_is_held", func(t *testing.T) {
		r := prRig(t, rateConfig(3))
		limitedGate(r)
		r.f.answerFor(holdPR(7))
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.hasEvent("a1", model.EventForgeHoldStarted))
		calls := r.f.prCalls()
		r.report(r.startPR("a2", ""), model.Result{Kind: model.ResultDonePR, PR: 7})
		r.until(func() bool { return r.timers("a2")[TimerHeadRetry].Equal(epoch.Add(holdEnd)) })
		if got := r.f.prCalls(); got != calls {
			t.Errorf("forge PR reads = %d, want %d: a2 waits for the hold", got, calls)
		}
		if evs := r.events("a2", model.EventForgeHoldStarted); len(evs) != 0 {
			t.Errorf("a2 hold events = %v, want none: the account has one hold", evs)
		}
		r.f.answer(greenPR())
		r.advance(holdEnd)
		r.until(r.hasEvent("a2", model.EventGateVerdict))
	})

	t.Run("GH-94_a_limit_past_the_configured_resets_asks_the_owner_with_the_count", func(t *testing.T) {
		r := prRig(t, rateConfig(2))
		limitedGate(r)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		for range 10 {
			if !r.nextRetry() {
				break
			}
			r.f.mu.Lock()
			r.f.errs = append(r.f.errs[:0:0], nil)
			for range 7 {
				r.f.errs = append(r.f.errs, &forge.RateLimitedError{Until: r.clk.Now().Add(time.Minute), Detail: "again"})
			}
			r.f.reads = 0
			r.f.mu.Unlock()
		}
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, "2 consecutive") || !strings.Contains(got, "gate.rate_limit_resets") {
			t.Errorf("task detail = %q, want the count of resets and the config key", got)
		}
	})
}
