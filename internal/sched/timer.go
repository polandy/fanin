package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ResultDetail is the detail of a stalled run that moves back to working before it is reported.
const ResultDetail = "result reported"

// The reasons the worker timeout spares a run, as logged.
const (
	spareUnknown = "status unknown"
	spareWorking = "busy"
	spareDialog  = "blocked on a dialog"
	spareBG      = "own background work"
	spareLock    = "holds the merge lock"
	spareLease   = "holds a background lease"
	spareVerify  = "verify in flight"
)

// TimeoutDetail leads the detail of a run the worker_timeout timer ended (SCENARIOS WD-1).
const TimeoutDetail = model.DetailTimeout

// applyStoreEvent applies one store event of a scheduled project.
func (s *Scheduler) applyStoreEvent(ctx context.Context, ev model.Event) error {
	p, ok := s.project(ev.Project)
	if !ok {
		return nil
	}
	s.resetRepairs(ev)
	switch ev.Type {
	case model.EventProgress:
		if w := s.watched[ev.RunID]; w != nil && fromHooks(ev.Detail) {
			w.hooked = true
		}
		return s.moveRun(ctx, ev.RunID, model.RunStalled, model.RunWorking, model.DetailUnstalled, nil)
	case model.EventResultReported:
		if err := s.reported(ctx, ev); err != nil {
			return err
		}
		if err := s.resultAnswered(ctx, ev); err != nil {
			return err
		}
		if err := s.finishAnalysis(ctx, p, ev); err != nil {
			return err
		}
		return s.finishPR(ctx, p, ev)
	case model.EventTokenUsage:
		return s.checkBudget(ctx, p, ev)
	case model.EventRunState:
		return s.reconcile(ctx, ev.TaskID)
	case model.EventTaskState:
		if err := s.reconcile(ctx, ev.TaskID); err != nil {
			return err
		}
		s.onStuckAt(ctx, ev.TaskID, ev.Seq)
		return s.laneFailed(ctx, p, ev)
	case model.EventFixDuplicate:
		return s.noteDuplicate(ctx, p, ev)
	case model.EventTaskCreated:
		s.onStuckAt(ctx, ev.TaskID, ev.Seq)
	case model.EventProjectResumed:
		delete(s.stopped, ev.Project)
	case model.EventOwnerIntervened, model.EventOwnerGo:
		return s.ownerEvent(ctx, p, ev)
	case model.EventHoldSet:
		if err := s.armHolds(ctx, ev.Project); err != nil {
			return err
		}
		return s.retryFixHeld(ctx, ev.TaskID)
	case model.EventHoldLifted:
		if err := s.retryHeld(ctx, ev.Project); err != nil {
			return err
		}
		return s.resumeFixWaiters(ctx, ev.Project, ev.TaskID)
	case model.EventTaskCancelled:
		return s.laneCancelled(ctx, p, ev.TaskID)
	case model.EventMerged:
		return s.laneMerged(ctx, p, ev)
	case model.EventTaskResumed, model.EventTaskMarkedDone:
		return s.resumed(ctx, p, ev)
	case model.EventScopeWidened:
		return s.repostScope(ctx, p, ev.TaskID)
	case model.EventQuestionAsked:
		return s.scopeAsked(ctx, p, ev)
	case model.EventQuestionAnswered:
		if err := s.blockerAnswered(ctx, p, ev); err != nil {
			return err
		}
		s.reask(ctx, ev.TaskID)
		return s.scopeAnswered(ctx, p, ev)
	case model.EventGateRetried:
		if err := s.finishAnalysis(ctx, p, ev); err != nil {
			return err
		}
		return s.finishPR(ctx, p, ev)
	case model.EventSuppressed:
		s.suppressedAlarm(ctx, p, ev)
	case model.EventUndriven, model.EventDriven:
		s.undriven.mark(ev)
	}
	return nil
}

// reported moves the run to reported and disarms its timers (reportTimers): the result is in.
func (s *Scheduler) reported(ctx context.Context, ev model.Event) error {
	timers, err := s.reportTimers(ctx, ev.TaskID)
	if err != nil {
		return err
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, err := tx.Run(ctx, ev.RunID)
		if err != nil {
			return err
		}
		if run.State == model.RunStalled {
			if err := tx.SetRunState(ctx, run.ID, model.RunWorking, ResultDetail); err != nil {
				return err
			}
			run.State = model.RunWorking
		}
		if run.State == model.RunWorking {
			if err := tx.SetRunState(ctx, run.ID, model.RunReported, ""); err != nil {
				return err
			}
		}
		if run.Branch == "" && run.Result != nil && run.Result.Branch != "" {
			if err := tx.SetRunBranch(ctx, run.ID, run.Result.Branch); err != nil {
				return err
			}
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return fmt.Errorf("sched: record the result of run %s: %w", ev.RunID, err)
	}
	return nil
}

// reconcile drops the watch and the timers of a task whose task or latest run has ended.
func (s *Scheduler) reconcile(ctx context.Context, id model.TaskID) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	if !task.State.Terminal() && (len(runs) == 0 || !runs[len(runs)-1].State.Terminal()) {
		return nil
	}
	for _, r := range runs {
		s.unwatch(r.ID)
		delete(s.quota.since, r.ID)
		delete(s.quota.owed, r.ID)
		delete(s.quota.wall, r.ID)
	}
	delete(s.gates, id)
	if task.State.Terminal() {
		delete(s.reviewed, id)
		delete(s.reviewFails, id)
		delete(s.verified, id)
		delete(s.verifyFails, id)
		delete(s.verifyOut, id)
		delete(s.verifyWaits, id)
		delete(s.readyHead, id)
		delete(s.goHead, id)
		delete(s.heads.gated, id)
		delete(s.heads.moving, id)
		delete(s.heads.owed, id)
	}
	timers, err := s.taskTimers(ctx, id)
	if err != nil || len(timers) == 0 {
		return err
	}
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error { return disarm(ctx, tx, timers) })
}

// TimerFiredLog is logged at debug level for each due timer the loop handles; the harness checks that it made progress.
const TimerFiredLog = "sched: timer fired"

// fireTimers handles every due timer of a scheduled project.
func (s *Timers) fireTimers(ctx context.Context) error {
	if err := s.host.payBudgets(ctx); err != nil {
		return err
	}
	timers, err := s.d.Store.DueTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the due timers: %w", err)
	}
	for _, t := range inFiringOrder(timers) {
		p, ok := s.host.project(t.Project)
		if !ok || !ownTimer(t.Kind) || s.host.errHeld(p.Name) {
			continue
		}
		s.logFor(p.Name, t.TaskID, "").DebugContext(ctx, TimerFiredLog, "timer", t.Kind)
		if err := s.host.firerOf(t.Kind)(ctx, p, t); err != nil {
			if ctx.Err() != nil {
				return err
			}
			s.host.holdProject(ctx, p.Name, s.logFor(p.Name, t.TaskID, ""),
				fmt.Errorf("sched: %s timer of task %s: %w", t.Kind, t.TaskID, err))
		}
	}
	return nil
}

// fire handles one due timer; a timer of an ended or reported run is only disarmed, except the gate's.
func (s *Timers) fire(ctx context.Context, p config.Project, t store.Timer) error {
	task, err := s.d.Store.Task(ctx, t.TaskID)
	if err != nil {
		return err
	}
	runs, err := s.d.Store.Runs(ctx, t.TaskID)
	if err != nil {
		return err
	}
	if fire := s.taskFirer(t.Kind); fire != nil {
		return fire(ctx, p, t, task, runs)
	}
	if runEnded(task, runs) {
		return s.rearm(ctx, t, time.Time{}, nil)
	}
	run := runs[len(runs)-1]
	if held, err := s.quotaHolds(ctx, p, t, run); err != nil || held {
		return err
	}
	if t.Kind == TimerAwait {
		return s.fireAwait(ctx, p, t, run)
	}
	act, err := s.host.activity(ctx, run)
	if err != nil {
		return err
	}
	now := s.d.Clock.Now()
	if t.Kind == TimerStall {
		limit := p.StallAfter.Std()
		if due := act.Add(limit); due.After(now) {
			return s.spareRecent(ctx, p, t, run, due, now)
		}
		busy, err := s.host.busyReason(ctx, task.ID, run)
		if err != nil {
			return err
		}
		if busy != "" {
			s.logFor(p.Name, task.ID, run.ID).InfoContext(ctx, "sched: stall spared: "+busy,
				"agent", run.Worker.Agent)
			return s.rearm(ctx, t, now.Add(limit), sparedProgress(p.Name, run, model.ProgressStallSparedPrefix+busy))
		}
		if err := s.rearm(ctx, t, now.Add(limit), nil); err != nil {
			return err
		}
		return s.stallUnlessOwner(ctx, p, run, act, now)
	}
	return s.fireTimeout(ctx, p, t, task, run, act)
}

// rearm disarms t and, unless due is zero, arms it again at due, in one transaction with extra; a timer an
// earlier one of the same step disarmed is left alone.
func (s *Timers) rearm(ctx context.Context, t store.Timer, due time.Time,
	extra func(context.Context, *store.Tx) error) error {
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.DisarmTimer(ctx, t.ID); errors.Is(err, store.ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
		if !due.IsZero() {
			if _, err := tx.ArmTimer(ctx, store.Timer{Project: t.Project, TaskID: t.TaskID, Kind: t.Kind,
				DueAt: due}); err != nil {
				return err
			}
		}
		if extra == nil {
			return nil
		}
		return extra(ctx, tx)
	})
}

// taskTimers returns the armed timers of task's runs; the ci hold timer belongs to the hold, the auto resume and
// spawn retry timers to the queued task, the state budget to the task (armStateBudget).
func (s *Timers) taskTimers(ctx context.Context, task model.TaskID) ([]store.Timer, error) {
	all, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the armed timers: %w", err)
	}
	var out []store.Timer
	for _, t := range all {
		if t.TaskID == task && t.Kind != TimerCIHold && t.Kind != TimerAutoResume && t.Kind != TimerSpawnRetry && t.Kind != TimerStateBudget {
			out = append(out, t)
		}
	}
	return out, nil
}

// armTimers arms the given kinds for task, each due one limit from now.
func armTimers(ctx context.Context, tx *store.Tx, p config.Project, task model.TaskID, now time.Time,
	kinds ...string) error {
	for _, kind := range kinds {
		limit := min(p.WorkerTimeout.Std(), p.WorkerMaxWall.Std())
		switch kind {
		case TimerStall:
			limit = p.StallAfter.Std()
		case TimerAwait:
			limit = FooterWait(p)
		}
		if _, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: task, Kind: kind,
			DueAt: now.Add(limit)}); err != nil {
			return err
		}
	}
	return nil
}

// FooterWait is the pause between two looks at a footer-held stop: every wait fits into one stall_after.
func FooterWait(p config.Project) time.Duration {
	return p.StallAfter.Std() / (MaxFooterWaits + 1)
}

// awaitFooter counts one more wait when count is set and looks again one FooterWait later; a wait already
// armed looks again by itself, so the status read after a restart counts no second one (RP-2). A verify in
// flight is awaited the same way, uncounted (AW-56).
func (s *Timers) awaitFooter(ctx context.Context, p config.Project, run model.Run, count bool) error {
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(timers, func(t store.Timer) bool { return t.Kind == TimerAwait }) {
		return nil
	}
	now := s.d.Clock.Now()
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if count {
			run.Budget.FooterWaits++
			if err := tx.SetRunCounts(ctx, run.ID, run.Budget); err != nil {
				return err
			}
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerAwait)
	})
	if err != nil {
		return fmt.Errorf("sched: await the footer of run %s: %w", run.ID, err)
	}
	return nil
}
