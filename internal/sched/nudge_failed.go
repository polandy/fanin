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
				if err := tx.SetTaskStateCause(ctx, run.TaskID, model.TaskFailed, model.StopWorker, detail); err != nil {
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

// nudgeGone continues a task whose worker terminal is gone in a fresh run on the same branch and PR; the run's
// first instruction is the nudge text that could not be delivered (GH-75). It reports whether it took the failure.
func (s *Scheduler) nudgeGone(ctx context.Context, p config.Project, run model.Run, cause error, text string) bool {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.WarnContext(ctx, "sched: terminal gone, continuing in a fresh run", "agent", run.Worker.Agent, "err", cause)
	reason := fmt.Sprintf("%s%s failed: %v", NudgeFailedDetail, run.Worker.Agent, cause)
	note := GoneFirstInstruction + text
	err := s.handOverWith(ctx, p, run, reason, model.RolloverLost, model.TaskNeedsOwner, handOpts{notes: []string{note}})
	if err != nil {
		log.ErrorContext(ctx, "sched: cannot continue in a fresh run", "err", err)
		return false
	}
	return true
}

// GoneFirstInstruction leads the handover note that carries the undelivered nudge into the fresh run.
const GoneFirstInstruction = "Your first instruction, which the previous worker never received: "

// nudgeLost takes a nudge the runtime did not deliver: half a paste in the box stalls the run, which hands it over
// (AW-63); any other cause fails it (AW-13).
func (s *Scheduler) nudgeLost(ctx context.Context, p config.Project, run model.Run, cause error) {
	if !errors.Is(cause, runtime.ErrPasteBroken) {
		s.nudgeFailed(ctx, p, run, cause)
		return
	}
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: nudge pasted only in part", "agent",
		run.Worker.Agent, "err", cause)
	if err := s.stall(ctx, p, run.ID, StalledDetail+string(runtime.StallPasteBroken), model.StallPasteBroken,
		""); err != nil {
		s.fail(ctx, err)
	}
}
