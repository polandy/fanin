package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// nudgeFailed ends the run and its task failed, or queues the task again when the worker's terminal is gone (HC-11): nothing is awaited after a lost nudge (AW-13).
func (s *Scheduler) nudgeFailed(ctx context.Context, p config.Project, run model.Run, cause error) {
	detail := fmt.Sprintf("%s%s failed: %v", NudgeFailedDetail, run.Worker.Agent, cause)
	gone := errors.Is(cause, runtime.ErrTerminalGone)
	s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: nudge failed", "agent", run.Worker.Agent,
		"err", cause)
	timers, err := s.taskTimers(ctx, run.TaskID)
	resume := false
	if err == nil && autoResumable(cause) {
		var spent bool
		spent, err = s.autoResumeSpent(ctx, run.TaskID)
		resume = !spent
	}
	if err == nil {
		err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			cur, err := tx.Run(ctx, run.ID)
			if err != nil {
				return err
			}
			if cur.State.CanTransition(model.RunFailed) == nil {
				if err := tx.SetRunState(ctx, run.ID, model.RunFailed, detail); err != nil {
					return err
				}
			}
			task, err := tx.Task(ctx, run.TaskID)
			if err != nil {
				return err
			}
			if gone && task.State.CanTransition(model.TaskQueued) == nil {
				// The worker is gone, not the task: a new run continues it (HC-11).
				if err := tx.SetTaskState(ctx, run.TaskID, model.TaskQueued, detail); err != nil {
					return err
				}
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: p.Name,
					TaskID: run.TaskID, RunID: run.ID, Detail: detail}); err != nil {
					return err
				}
			} else if task.State.CanTransition(model.TaskFailed) == nil {
				if err := tx.SetTaskState(ctx, run.TaskID, model.TaskFailed, detail); err != nil {
					return err
				}
				if resume {
					if err := s.armAutoResume(ctx, tx, p.Name, run.TaskID); err != nil {
						return err
					}
				}
			}
			return disarm(ctx, tx, timers)
		})
	}
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: record the failed nudge of %s: %w", run.ID, err))
		return
	}
	s.unwatch(run.ID)
}
