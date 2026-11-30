package sched

import (
	"cmp"
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// PushedNudges is how many pushed reports of one task get a nudge; the next one asks the owner (GH-16).
const PushedNudges = 1

// SecuredNudges is how many pushed reports after nudge-secure a task keeps live without using PushedNudges (GH-19).
const SecuredNudges = 1

// pushedNudge sends a worker that opens its own PR back to work with nudge-pushed while the task has had fewer
// than PushedNudges; the first pushed report after nudge-secure gets nudge-secured instead and costs no
// PushedNudges. ok reports whether it did (SCENARIOS GH-16, GH-19).
func (s *Scheduler) pushedNudge(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) (ok bool, err error) {
	if !s.endsWithPR(p, task) {
		return false, nil
	}
	if run.Budget.SecureNudges > 0 {
		n, err := s.nudgesOf(ctx, task.ID, prompt.NudgeSecured)
		if err != nil {
			return false, err
		}
		if n < SecuredNudges {
			return true, s.resumePushed(ctx, p, run, prompt.NudgeSecured, res)
		}
	}
	n, err := s.nudgesOf(ctx, task.ID, prompt.NudgePushed)
	if err != nil || n >= PushedNudges {
		return false, err
	}
	return true, s.resumePushed(ctx, p, run, prompt.NudgePushed, res)
}

// resumePushed sets the run working, rearms its timers and sends nudge.
func (s *Scheduler) resumePushed(ctx context.Context, p config.Project, run model.Run, nudge prompt.Name,
	res model.Result) error {
	now := s.d.Clock.Now()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(nudge)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: send %s back to work after pushed: %w", run.TaskID, err)
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, nudge, prompt.Vars{Hint: res.Branch}, nil, nil)
}

// endsWithPR reports whether the task's worker opens its own PR.
func (s *Scheduler) endsWithPR(p config.Project, task model.Task) bool {
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	return promptName(kind, task.Shape, s.d.Config.Forges[p.Forge].Kind) == prompt.Worker
}
