package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// AutoResumeAfter is how long a task whose worker could not be reached waits before its one automatic resume
// (SCENARIOS AW-50).
const AutoResumeAfter = 30 * time.Minute

// autoResumable reports whether cause is a worker that could not be reached or driven; a gone terminal is queued
// again at once (HC-11). Spent budgets, spawn failures and identity blocks never get here (AW-50).
func autoResumable(cause error) bool {
	return !errors.Is(cause, runtime.ErrTerminalGone) &&
		(errors.Is(cause, runtime.ErrUnreachable) || errors.Is(cause, runtime.ErrPromptRefused))
}

// autoResumeSpent reports whether task id was already resumed by itself once after an unreachable worker.
func (s *Scheduler) autoResumeSpent(ctx context.Context, id model.TaskID) (bool, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	for _, ev := range evs {
		if ev.Type == model.EventAutoResumed && !isStallResume(ev) {
			return true, nil
		}
	}
	return false, nil
}

// armAutoResume arms the one automatic resume of a task that failed on an unreachable worker.
func (s *Scheduler) armAutoResume(ctx context.Context, tx *store.Tx, project string, id model.TaskID) error {
	_, err := tx.ArmTimer(ctx, store.Timer{Project: project, TaskID: id, Kind: TimerAutoResume,
		DueAt: s.d.Clock.Now().Add(AutoResumeAfter)})
	return err
}

// fireAutoResume queues a still failed task for a fresh run and records auto_resumed with the failure; a task
// that moved on only loses the timer (AW-50).
func (s *Scheduler) fireAutoResume(ctx context.Context, p config.Project, t store.Timer) error {
	cause, runID, err := s.lastFailure(ctx, t.TaskID)
	if err != nil {
		return err
	}
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.DisarmTimer(ctx, t.ID); errors.Is(err, store.ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		task, err := tx.Task(ctx, t.TaskID)
		if err != nil || task.State != model.TaskFailed {
			return err
		}
		detail := fmt.Sprintf("worker unreachable, resumed after %s: %s", AutoResumeAfter, cause)
		if err := tx.SetTaskState(ctx, t.TaskID, model.TaskQueued, detail); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventAutoResumed, Project: p.Name, TaskID: t.TaskID,
			RunID: runID, Detail: detail})
		return err
	})
}

// lastFailure is the detail of the task's latest task_state event and the run it names.
func (s *Scheduler) lastFailure(ctx context.Context, id model.TaskID) (string, model.RunID, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return "", "", fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == model.EventTaskState {
			return evs[i].Detail, evs[i].RunID, nil
		}
	}
	return "", "", nil
}
