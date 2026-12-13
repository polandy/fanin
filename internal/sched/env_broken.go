package sched

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// envBrokenBefore reports whether an earlier pause of the task named the same env_broken cause, compared without case
// and spacing differences (BR-14).
func (s *Scheduler) envBrokenBefore(ctx context.Context, id model.TaskID, text string) (bool, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	cause := normalizeCause(text)
	for _, ev := range evs {
		if ev.Type != model.EventTaskState || !strings.HasPrefix(ev.Detail, PausedDetail) {
			continue
		}
		_, after, ok := strings.Cut(ev.Detail, ": "+string(model.ReasonEnvBroken)+": ")
		if !ok {
			_, after, ok = strings.Cut(ev.Detail, ": "+RepeatedEnvDetail)
		}
		if ok && normalizeCause(after) == cause {
			return true, nil
		}
	}
	return false, nil
}

// normalizeCause lowercases text and collapses its white space.
func normalizeCause(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

// restartResume queues the task again, once, when its env_broken block fell in a daemon restart: fanind recorded a
// drain since the run started (BR-7). It reports whether it did.
func (s *Scheduler) restartResume(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) (bool, error) {
	evs, err := s.d.Store.Events(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of %s: %w", task.ID, err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventTaskResumed && strings.HasPrefix(ev.Detail, RestartResumeDetail) {
			n++
		}
	}
	if n >= RestartResumes {
		return false, nil
	}
	restarted, err := s.restartedSince(ctx, run.StartedAt)
	if err != nil || !restarted {
		return false, err
	}
	detail := RestartResumeDetail + run.Worker.Agent + ": " + res.Text
	timers, err := s.taskTimers(ctx, task.ID)
	if err != nil {
		return false, err
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, task.ID, model.TaskQueued, detail); err != nil {
			return err
		}
		if err := endRun(ctx, tx, run.ID, detail); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: p.Name, TaskID: task.ID,
			RunID: run.ID, Detail: detail}); err != nil {
			return err
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return false, fmt.Errorf("sched: queue %s again after a daemon restart: %w", task.ID, err)
	}
	s.logFor(p.Name, task.ID, run.ID).WarnContext(ctx, "sched: "+detail, "agent", run.Worker.Agent)
	if run.Worker.Pane != "" {
		s.closePane(ctx, p, run)
	}
	return true, nil
}

// restartedSince reports whether a drain_started event was recorded at or after since.
func (s *Scheduler) restartedSince(ctx context.Context, since time.Time) (bool, error) {
	var after int64
	for {
		evs, err := s.d.Store.EventsAfter(ctx, after, restartScanPage)
		if err != nil {
			return false, fmt.Errorf("sched: read the daemon events: %w", err)
		}
		for _, ev := range evs {
			if ev.Type == model.EventDrainStarted && !ev.At.Before(since) {
				return true, nil
			}
		}
		if len(evs) < restartScanPage {
			return false, nil
		}
		after = evs[len(evs)-1].Seq
	}
}
