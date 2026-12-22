package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// gateNoPRResult is the detail of a gating task whose latest result names no PR.
const gateNoPRResult = "gating without a PR; the latest result is %s, not %s"

// ungated handles a gating task whose runs name no done_pr PR: a blocked result asks the owner, any other result
// blocks the task, no result reads the gate of the task's own PR; the gate state goes on every exit but the read.
func (s *GateControl) ungated(ctx context.Context, p config.Project, task model.Task, runs []model.Run) error {
	if len(runs) == 0 {
		return nil
	}
	run := runs[len(runs)-1]
	res := run.Result
	if res == nil && task.PR > 0 {
		return s.host.gateTurn(ctx, p, run, task.PR)
	}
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
