package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// gateNoPRResult is the detail of a gating task whose latest result names no PR.
const gateNoPRResult = "gating without a PR; the latest result is %s, not %s"

// ungated handles a gating task whose runs name no done_pr PR: the PR fanind opened itself is gated (mergePR), else
// a blocked result asks the owner and any other blocks the task; the gate state goes on every exit but the read.
func (s *GateControl) ungated(ctx context.Context, p config.Project, task model.Task, runs []model.Run) error {
	if len(runs) == 0 {
		return nil
	}
	if run, pr, ok := mergePR(task, runs); ok {
		return s.host.gateTurn(ctx, p, run, pr)
	}
	run := runs[len(runs)-1]
	res := run.Result
	delete(s.host.gateStates(), task.ID)
	switch {
	case res == nil:
		return s.host.blockAnalysis(ctx, p, run, model.StopOther, GateNoPRDetail)
	case res.Kind == model.ResultBlocked:
		return s.host.askOwner(ctx, p, run, blockedCause(res.Reason), BlockedDetail+run.Worker.Agent+": "+res.Text)
	}
	return s.host.blockAnalysis(ctx, p, run, model.StopOther, fmt.Sprintf(gateNoPRResult, res.Kind,
		model.ResultDonePR))
}

// mergePR is gatedPR, or the newest run and the task's own PR when no run reported a done_pr but one pushed its
// branch or the newest has no result: fanind opened that PR itself (SCENARIOS GT-1, MG-39).
func mergePR(t model.Task, runs []model.Run) (model.Run, int, bool) {
	if run, pr, ok := gatedPR(runs); ok {
		return run, pr, true
	}
	if t.PR <= 0 || len(runs) == 0 {
		return model.Run{}, 0, false
	}
	last := runs[len(runs)-1]
	pushed := slices.ContainsFunc(runs, func(r model.Run) bool {
		return r.Result != nil && r.Result.Kind == model.ResultPushed
	})
	if last.Result != nil && !pushed {
		return model.Run{}, 0, false
	}
	return last, t.PR, true
}
