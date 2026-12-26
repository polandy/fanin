package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// gateNoPRResult is the detail of a gating task whose latest result names no PR.
const gateNoPRResult = "gating without a PR; the latest result is %s, not %s"

// noResultKind names the missing result of a run that reported none.
const noResultKind = "none"

// ErrNoMergePR is a gating task whose merge was asked for that has no PR (SCENARIOS MG-40).
var ErrNoMergePR = errors.New("sched: gating task without a PR")

// NoMergePRLog is the warning of a merge refused with ErrNoMergePR.
const NoMergePRLog = "sched: gating task has no PR to merge"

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
// pushed its branch, a run once reported that very PR, or the newest has no result. Without one, only the newest run's
// own done_pr counts, never an older one (SCENARIOS GT-1, MG-40, MG-41, MG-42).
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
		return r.ReportedPR == t.PR ||
			r.Result != nil && (r.Result.Kind == model.ResultPushed || r.Result.Kind == model.ResultDonePR)
	})
	if !named {
		return model.Run{}, 0, false
	}
	return last, t.PR, true
}

// retriedPR is the newest of runs and the PR whose head a gate retry of task t reads although that run reported no PR:
// it has no result, or the owner answered its block (SCENARIOS MG-41).
func (s *GateControl) retriedPR(ctx context.Context, t model.Task, runs []model.Run) (model.Run, int, bool, error) {
	run, pr, ok := mergePR(t, runs)
	if !ok || t.Shape != model.ShapePR || t.State != model.TaskRunning {
		return model.Run{}, 0, false, nil
	}
	if run.Result == nil {
		return run, pr, true, nil
	}
	if _, blocked := standingBlock(runs[len(runs)-1:]); !blocked {
		return model.Run{}, 0, false, nil
	}
	answered, err := blockAnswered(ctx, s.d.Store, run)
	if err != nil {
		return model.Run{}, 0, false, fmt.Errorf("sched: read the owner's answer to the block of %s: %w", run.ID, err)
	}
	return run, pr, answered, nil
}

// gateRetried reads the head of retriedPR for ev; a run still at work counts as reported first, as after a head move.
// It reports false when the run's own result decides.
func (s *GateControl) gateRetried(ctx context.Context, p config.Project, t model.Task, ev model.Event) (bool, error) {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
	}
	run, pr, ok, err := s.retriedPR(ctx, t, runs)
	if err != nil || !ok || run.ID != ev.RunID {
		return false, err
	}
	switch run.State {
	case model.RunReported:
	case model.RunWorking, model.RunStalled:
		if ev.Type != model.EventGateRetried {
			return false, nil
		}
		if run, err = s.host.headReport(ctx, p, run); err != nil {
			return false, err
		}
	default:
		return false, nil
	}
	return true, s.host.clashHold(ctx, p, t, run, pr, func(cur model.Run) error { return s.checkHead(ctx, p, cur, pr) })
}

// reportedRun is the run of ev, whose result decides next; retried says gateRetried took ev instead.
func (s *GateControl) reportedRun(ctx context.Context, p config.Project, t model.Task, ev model.Event) (run model.Run,
	retried bool, err error) {
	if retried, err = s.gateRetried(ctx, p, t, ev); retried || err != nil {
		return run, retried, err
	}
	if run, err = s.d.Store.Run(ctx, ev.RunID); err != nil {
		return run, false, fmt.Errorf("sched: read run %s: %w", ev.RunID, err)
	}
	return run, false, nil
}

// noMergePR logs and returns ErrNoMergePR for gating task id with the kind of its newest run's result.
func (s *MergeQueue) noMergePR(ctx context.Context, p config.Project, id model.TaskID, runs []model.Run) error {
	var run model.RunID
	kind := noResultKind
	if len(runs) > 0 {
		last := runs[len(runs)-1]
		run = last.ID
		if last.Result != nil {
			kind = string(last.Result.Kind)
		}
	}
	s.logFor(p.Name, id, run).WarnContext(ctx, NoMergePRLog, "result", kind)
	return fmt.Errorf("%w: task %s, newest result %s; report done_pr with the PR number", ErrNoMergePR, id, kind)
}
