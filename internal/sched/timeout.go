package sched

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// BGFooterMax is how long a worker's own background-shell footer spares it from the timeout (SCENARIOS WD-2).
const BGFooterMax = 180 * time.Minute

// timeoutGateLog is logged when a timed-out run had reported a PR, which is gated instead (SCENARIOS WD-6).
const timeoutGateLog = "sched: worker timed out after reporting a PR; gating the PR"

// wallFormat is the handover reason of a run past worker_max_wall (SCENARIOS WD-5).
const wallFormat = "wall time spent: running for %s, limit %s"

// fireTimeout ends a run without a heartbeat or result for worker_timeout, unless it is spared (WD-1, WD-2): a
// reported PR is gated (WD-6), else a fresh run takes over while runs remain (WD-7). A working run past
// worker_max_wall is handed over (WD-5).
func (s *Timers) fireTimeout(ctx context.Context, p config.Project, t store.Timer, task model.Task, run model.Run,
	act time.Time) error {
	limit := p.WorkerTimeout.Std()
	now := s.d.Clock.Now()
	log := s.logFor(p.Name, task.ID, run.ID)
	credit, err := s.host.wallCredit(ctx, run)
	if err != nil {
		return err
	}
	wall := run.StartedAt.Add(p.WorkerMaxWall.Std() + credit)
	walled := !wall.After(now)
	if s.d.Drain.Draining() {
		wall = later(wall, now.Add(SlotRepoll)) // the limit moves with the clock
	}
	if due := act.Add(limit); due.After(now) {
		if !walled {
			log.InfoContext(ctx, "sched: worker timeout spared", "agent", run.Worker.Agent, "reason", "recent activity")
			return s.rearm(ctx, t, minTime(due, wall), nil)
		}
		reason, _, err := s.spared(ctx, p, task, run)
		if err != nil {
			return err
		}
		if reason != "" && reason != spareWorking {
			log.InfoContext(ctx, "sched: worker timeout spared", "agent", run.Worker.Agent, "reason", reason)
			return s.rearm(ctx, t, due, nil)
		}
		return s.wallOver(ctx, p, run, now)
	}
	reason, next, err := s.spared(ctx, p, task, run)
	if err != nil {
		return err
	}
	if reason == spareWorking && walled {
		return s.wallOver(ctx, p, run, now)
	}
	if reason != "" {
		log.InfoContext(ctx, "sched: worker timeout spared", "agent", run.Worker.Agent, "reason", reason)
		if !walled {
			next = minTime(next, wall)
		}
		return s.rearm(ctx, t, next, nil)
	}
	return s.timeOut(ctx, p, task, run, log)
}

// timeOut ends a run the worker timeout does not spare: a reported PR is gated (WD-6), a fresh run takes over
// while runs remain (WD-7), else the run times out and the task fails with its pane left open.
func (s *Timers) timeOut(ctx context.Context, p config.Project, task model.Task, run model.Run,
	log *slog.Logger) error {
	limit := p.WorkerTimeout.Std()
	timers, err := s.taskTimers(ctx, task.ID)
	if err != nil {
		return err
	}
	detail := TimeoutDetail + limit.String()
	if res := run.Result; res != nil && res.Kind == model.ResultDonePR && res.PR > 0 {
		log.InfoContext(ctx, timeoutGateLog, "agent", run.Worker.Agent, "pr", res.PR)
		return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := disarm(ctx, tx, timers); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, run.ID, *res)
		})
	}
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil {
		return err
	}
	if len(runs) < p.Budgets.MaxRunsPerTask {
		return s.host.handOver(ctx, p, run, detail, model.RolloverTimeout, model.TaskFailed)
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunTimedOut, detail); err != nil {
			return err
		}
		cur, err := tx.Task(ctx, task.ID)
		if err != nil {
			return err
		}
		if cur.State.CanTransition(model.TaskFailed) == nil {
			if err := tx.SetTaskStateCause(ctx, task.ID, model.TaskFailed, model.StopBudget, detail); err != nil {
				return err
			}
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return err
	}
	log.WarnContext(ctx, "sched: worker timed out; its pane stays open", "agent", run.Worker.Agent, "after", limit)
	s.host.unwatch(run.ID)
	return nil
}

// wallOver hands run over to a fresh run because it has been running for worker_max_wall.
func (s *Timers) wallOver(ctx context.Context, p config.Project, run model.Run, now time.Time) error {
	reason := fmt.Sprintf(wallFormat, now.Sub(run.StartedAt), p.WorkerMaxWall.Std())
	return s.host.handOver(ctx, p, run, reason, model.RolloverWallTime, model.TaskPaused)
}

// spared says why the timeout leaves the run alone and when it looks again; "" ends the run. An unknown status
// spares it: an unreadable state never ends a run (WD-3, FP-6).
func (s *Timers) spared(ctx context.Context, p config.Project, task model.Task, run model.Run) (string,
	time.Time, error) {
	now := s.d.Clock.Now()
	next := now.Add(p.WorkerTimeout.Std())
	w := s.host.watchOf(run.ID)
	switch {
	case w == nil || w.unknown || !w.seen:
		return spareUnknown, next, nil
	case w.last.Type == runtime.RunEventWorking:
		return spareWorking, next, nil
	case w.last.Type == runtime.RunEventDialog:
		return spareDialog, next, nil
	case w.heldInBackground(now):
		return spareBG, minTime(next, w.bgSince.Add(BGFooterMax)), nil
	}
	if busy, err := s.host.busyReason(ctx, task.ID, run); err != nil || busy != "" {
		return busy, next, err
	}
	locks, err := s.d.Store.Locks(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	for _, l := range locks {
		if l.Project == p.Name && !l.Expired(now) && (l.Holder == string(task.ID) || l.Holder == string(run.ID)) {
			return spareLock, next, nil
		}
	}
	return "", time.Time{}, nil
}
