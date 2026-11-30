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

// pushedNudge sends a worker that opens its own PR back to work with nudge-pushed while the task has had fewer
// than PushedNudges; ok reports whether it did (SCENARIOS GH-16).
func (s *Scheduler) pushedNudge(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) (ok bool, err error) {
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	if promptName(kind, task.Shape, s.d.Config.Forges[p.Forge].Kind) != prompt.Worker {
		return false, nil
	}
	n, err := s.nudgesOf(ctx, task.ID, prompt.NudgePushed)
	if err != nil || n >= PushedNudges {
		return false, err
	}
	now := s.d.Clock.Now()
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(prompt.NudgePushed)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return false, fmt.Errorf("sched: send %s back to work after pushed: %w", run.TaskID, err)
	}
	run.State = model.RunWorking
	return true, s.nudgeWith(ctx, p, run, prompt.NudgePushed, prompt.Vars{Hint: res.Branch}, nil, nil)
}
