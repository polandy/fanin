package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// gatingWithout puts a1 into gating with res as the latest result and a gate timer due now.
func (h *harness) gatingWithout(res *model.Result, timer bool) model.Run {
	h.t.Helper()
	run := h.startAnalysis("a1")
	if !timer {
		h.stop()
	}
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if res != nil {
			if err := tx.SetRunResult(ctx, run.ID, *res); err != nil {
				return err
			}
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunReported, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "a1", model.TaskGating, GatingDetail)
	})
	if timer {
		// The reported run's events disarm the task's timers; arm the gate's once the loop took them.
		h.quiet()
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "a1", Kind: gate.TimerWait,
				DueAt: h.clk.Now()})
			return err
		})
	}
	return run
}

const (
	noPR       = "gating without a PR"
	featBranch = "feat/x"
)

// see SCENARIOS SP-21
func TestGateWithoutPR(t *testing.T) {
	parallel(t)
	cases := []struct {
		name string
		res  *model.Result
		want string
	}{
		{string(model.ResultBlocked), &model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which DB?"},
			"which DB?"},
		{string(model.ResultPushed), &model.Result{Kind: model.ResultPushed, Branch: featBranch}, noPR},
		{string(model.ResultCommitted), &model.Result{Kind: model.ResultCommitted, Branch: featBranch}, noPR},
		{string(model.ResultIssue), &model.Result{Kind: model.ResultIssue, Issue: 7}, noPR},
		{string(model.ResultNothing), &model.Result{Kind: model.ResultNothing, Text: "no change"}, noPR},
		{"no_result", nil, GateNoPRDetail},
	}
	for _, c := range cases {
		for _, restart := range []bool{false, true} {
			name := "SP-21_timer_" + c.name
			if restart {
				name = "SP-21_restart_" + c.name
			}
			t.Run(name, func(t *testing.T) {
				h := newHarness(t, testConfig())
				h.start()
				h.gatingWithout(c.res, !restart)
				if restart {
					h.restartWith(func(*fakeRuntime) {})
				} else {
					h.advance(time.Second)
				}
				h.until(h.taskIn("a1", model.TaskNeedsOwner))
				if got := h.lastDetail("a1"); !strings.Contains(got, c.want) {
					t.Errorf("task detail = %q, want it to name %q", got, c.want)
				}
			})
		}
	}
}
