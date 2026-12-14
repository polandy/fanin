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

func TestAskOwnerSetsRetryable(t *testing.T) {
	permanent := errors.New("forge: 403 forbidden")
	transient := fmt.Errorf("forge: read: %w", forge.ErrNetwork)
	cases := []struct {
		name string
		ask  func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error
		want bool
	}{
		{"blocked_worker", func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error {
			return s.askOwner(ctx, p, run, BlockedDetail+"w: branch identity")
		}, false},
		{"permanent_read_error", func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error {
			return s.askOwnerErr(ctx, p, run, permanent, GateErrorDetail+"#1: "+permanent.Error())
		}, false},
		{"transient_read_error", func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error {
			return s.askOwnerErr(ctx, p, run, transient, GateErrorDetail+"#1: "+transient.Error())
		}, true},
		{"unclassified_read_error", func(s *Scheduler, ctx context.Context, p config.Project, run model.Run) error {
			return s.askOwnerErr(ctx, p, run, errors.New("boom"), GateErrorDetail+"#1: boom")
		}, false},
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
			if q.Retryable != c.want {
				t.Errorf("Retryable = %v, want %v", q.Retryable, c.want)
			}
			if got := q.Options[q.Recommended].Label; !c.want && got != owner.StuckCancel {
				t.Errorf("recommendation = %q, want %q for a question no retry helps", got, owner.StuckCancel)
			}
		})
	}
	t.Run("OA-25_a_spent_budget_is_not_retryable", func(t *testing.T) {
		h := autoHarness(t, true)
		if q := h.pausedWithQuestion(ownerTask("a1")); q.Retryable {
			t.Errorf("budget question Retryable = true, want false")
		}
	})
}

func TestAskOwnerErrSparesACancelledRead(t *testing.T) {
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
			err = h.s.askOwnerErr(ctx, h.alpha(), run, cancelled, GateErrorDetail+"#1: "+cancelled.Error())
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
			err = h.s.askOwnerErr(ctx, h.alpha(), run, forge.ErrAuth, GateErrorDetail+"#1: auth")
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
			err = h.s.askOwnerErr(ctx, h.alpha(), run, killed, GateErrorDetail+"#1: "+killed.Error())
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := h.questionsOf("a1"); n != 0 {
			t.Errorf("open questions after a read killed in drain = %d, want 0", n)
		}
		// Positive signal: a permanent error in the same drain still asks.
		h.onLoop(func(ctx context.Context) {
			err = h.s.askOwnerErr(ctx, h.alpha(), run, forge.ErrAuth, GateErrorDetail+"#1: auth")
		})
		if err != nil {
			t.Fatal(err)
		}
		h.stuckQuestion("a1")
	})
}
