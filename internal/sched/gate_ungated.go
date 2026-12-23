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
		return s.askBlocked(ctx, p, run)
	}
	return s.host.blockAnalysis(ctx, p, run, model.StopOther, fmt.Sprintf(gateNoPRResult, res.Kind,
		model.ResultDonePR))
}

// mergePR is the newest run and the PR a task gates and merges: its own PR (tasks.pr) once a run reported a done_pr or
// pushed its branch, or the newest has no result. Without one, only the newest run's own done_pr counts, never an
// older one (SCENARIOS GT-1, MG-40, MG-42).
func mergePR(t model.Task, runs []model.Run) (model.Run, int, bool) {
	if len(runs) == 0 {
		return model.Run{}, 0, false
	}
	last := runs[len(runs)-1]
	if t.PR <= 0 {
		if !holdsPR(last) || last.Result.PR <= 0 {
			return model.Run{}, 0, false
		}
		return last, last.Result.PR, true
	}
	named := last.Result == nil || slices.ContainsFunc(runs, func(r model.Run) bool {
		return r.Result != nil && (r.Result.Kind == model.ResultPushed || r.Result.Kind == model.ResultDonePR)
	})
	if !named {
		return model.Run{}, 0, false
	}
	return last, t.PR, true
}
