package sched

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// TestAskOwnerSetsCause covers SCENARIOS OA-25 and AU-1: each stop asks with its cause.
func TestAskOwnerSetsCause(t *testing.T) {
	parallel(t)
	permanent := errors.New("forge: 403 forbidden")
	transient := fmt.Errorf("forge: read: %w", forge.ErrNetwork)
	cases := []struct {
		name string
		ask  func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error
		want model.StopCause
	}{
		{"blocked_worker", func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error {
			return s.askOwner(ctx, p, run, model.StopOther, BlockedDetail+"w: branch identity")
		}, model.StopOther},
		{"permanent_read_error", func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error {
			return s.askOwnerErr(ctx, p, run, model.StopGate, permanent, GateErrorDetail+"#1: "+permanent.Error())
		}, model.StopGate},
		{"transient_read_error", func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error {
			return s.askOwnerErr(ctx, p, run, model.StopGate, transient, GateErrorDetail+"#1: "+transient.Error())
		}, model.StopTransient},
		{"unclassified_read_error", func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error {
			return s.askOwnerErr(ctx, p, run, model.StopGate, errors.New("boom"), GateErrorDetail+"#1: boom")
		}, model.StopGate},
	}
	for _, c := range cases {
		t.Run("OA-25_"+c.name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.withOwner()
			h.start()
			h.addTask(ownerTask("a1"))
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			run := h.run(RunID("a1", 1))
			var err error
			h.onLoop(func(ctx context.Context) { err = c.ask(h.s, ctx, h.alpha(), run) })
			if err != nil {
				t.Fatal(err)
			}
			q := h.stuckQuestion("a1")
			if q.Cause != c.want {
				t.Errorf("cause = %q, want %q", q.Cause, c.want)
			}
			got := q.Options[q.Recommended].Label
			if c.want != model.StopTransient && got != owner.StuckCancel {
				t.Errorf("recommendation = %q, want %q for a question no retry helps", got, owner.StuckCancel)
			}
		})
	}
	t.Run("AU-1_a_spent_budget_asks_with_the_budget_cause", func(t *testing.T) {
		h := autoHarness(t, true)
		if q := h.pausedWithQuestion(ownerTask("a1")); q.Cause == model.StopTransient {
			t.Errorf("budget question Retryable = true, want false")
		}
	})
}

func TestAskOwnerErrSparesACancelledRead(t *testing.T) {
	parallel(t)
	t.Run("GH-55_a_read_cancelled_by_shutdown_asks_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		run := h.run(RunID("a1", 1))
		cancelled := fmt.Errorf("read the required checks: %w", context.Canceled)
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.askOwnerErr(ctx, h.alpha(), run, model.StopGate, cancelled, GateErrorDetail+"#1: "+cancelled.Error())
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := h.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want 0", n)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("state = %s, want %s untouched", got, model.TaskRunning)
		}
		// A real error right after still asks, which proves the loop ran and the first call chose silence.
		h.onLoop(func(ctx context.Context) {
			err = h.s.askOwnerErr(ctx, h.alpha(), run, model.StopGate, forge.ErrAuth, GateErrorDetail+"#1: auth")
		})
		if err != nil {
			t.Fatal(err)
		}
		h.stuckQuestion("a1")
	})

	t.Run("GH-78_a_read_killed_during_drain_asks_nothing_and_a_real_error_still_asks", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.withOwner()
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		run := h.run(RunID("a1", 1))
		killed := fmt.Errorf("%w: gh api: killed by a signal (exit -1)", forge.ErrNetwork)
		h.drainSw.Start()
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.askOwnerErr(ctx, h.alpha(), run, model.StopGate, killed, GateErrorDetail+"#1: "+killed.Error())
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := h.questionsOf("a1"); n != 0 {
			t.Errorf("open questions after a read killed in drain = %d, want 0", n)
		}
		// Positive signal: a permanent error in the same drain still asks.
		h.onLoop(func(ctx context.Context) {
			err = h.s.askOwnerErr(ctx, h.alpha(), run, model.StopGate, forge.ErrAuth, GateErrorDetail+"#1: auth")
		})
		if err != nil {
			t.Fatal(err)
		}
		h.stuckQuestion("a1")
	})
}

// TestBlockedCause covers SCENARIOS AU-1: a blocked result stops with the cause of its reason.
func TestBlockedCause(t *testing.T) {
	cases := map[model.BlockedReason]model.StopCause{
		model.ReasonNeedsDecision:        model.StopUndecided,
		model.ReasonNeedsSecret:          model.StopSecret,
		model.ReasonEnvBroken:            model.StopEnv,
		model.ReasonVerifyRedOutsideDiff: model.StopOther,
		"":                               model.StopOther,
	}
	for reason, want := range cases {
		if got := blockedCause(reason); got != want {
			t.Errorf("AU-1 blockedCause(%q) = %q, want %q", reason, got, want)
		}
	}
}
