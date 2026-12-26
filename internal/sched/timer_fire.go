package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// taskFirer is the handler of a gate or head retry timer, which fire on the task whatever its runs; nil for a run
// timer.
func (s *Timers) taskFirer(kind string) func(context.Context, config.Project, store.Timer, model.Task, []model.Run) error {
	switch {
	case gateTimer(kind):
		return s.host.fireGate
	case kind == TimerHeadRetry:
		return s.host.fireHeadRetry
	}
	return nil
}

// runEnded says the task or its latest run has ended or reported: its run timers are only disarmed.
func runEnded(task model.Task, runs []model.Run) bool {
	return len(runs) == 0 || task.State.Terminal() || runs[len(runs)-1].State.Terminal() ||
		runs[len(runs)-1].State == model.RunReported
}

// quotaHolds holds the run while the model's usage limit stands, but for a footer wait; held is true when the
// quota holds the timer itself (SCENARIOS GH-65 to GH-67).
func (s *Timers) quotaHolds(ctx context.Context, p config.Project, t store.Timer, run model.Run) (bool, error) {
	if until, active := s.host.quotaUntil(); active && t.Kind != TimerAwait {
		if err := s.host.holdRun(ctx, p, run, "", until); err != nil {
			return true, err
		}
	}
	return s.host.quotaHeldTimer(ctx, p, t, run)
}

// fireAwait looks again at a worker that stopped while its background footer was live (SCENARIOS AW-11).
func (s *Timers) fireAwait(ctx context.Context, p config.Project, t store.Timer, run model.Run) error {
	w := s.host.watchOf(run.ID)
	if w != nil && !w.seen {
		// The status is not read yet after a restart: the wait looks again later (RP-2).
		return s.rearm(ctx, t, s.d.Clock.Now().Add(FooterWait(p)), nil)
	}
	if err := s.rearm(ctx, t, time.Time{}, nil); err != nil {
		return err
	}
	if w != nil && w.last.Type == runtime.RunEventIdle {
		return s.silentStop(ctx, p, w, w.last)
	}
	return nil
}

// spareRecent spares the stall of a run with recent activity until due; background work held is recorded.
func (s *Timers) spareRecent(ctx context.Context, p config.Project, t store.Timer, run model.Run, due,
	now time.Time) error {
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: stall spared: recent activity",
		"agent", run.Worker.Agent)
	if w := s.host.watchOf(run.ID); w != nil && w.heldInBackground(now) {
		return s.rearm(ctx, t, due, sparedProgress(p.Name, run, model.ProgressStallSparedBG))
	}
	return s.rearm(ctx, t, due, nil)
}

// stallUnlessOwner stalls a run without a heartbeat since act, unless it waits on the owner.
func (s *Timers) stallUnlessOwner(ctx context.Context, p config.Project, run model.Run, act, now time.Time) error {
	waits, err := s.host.waitsOnOwner(ctx, run, act)
	if err != nil {
		return err
	}
	if waits {
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: stall spared: waits on the owner",
			"agent", run.Worker.Agent)
		return nil
	}
	detail := fmt.Sprintf("%sno heartbeat for %s", StalledDetail, p.StallAfter.Std())
	if w := s.host.watchOf(run.ID); w != nil && w.heldInBackground(now) {
		detail += fmt.Sprintf("; background work held it, its pane output did not change for %s",
			now.Sub(act).Round(time.Second))
	}
	return s.stall(ctx, p, run.ID, detail, model.StallNoHeartbeat, "")
}

// TimerRetryMax bounds the wait before a failed timer is tried again, which starts at RetryAfter and doubles.
const TimerRetryMax = 30 * time.Minute

// TimerFailedLog is logged for each failure of a task's timer (SCENARIOS WD-41).
const TimerFailedLog = "sched: timer failed, tried again later"

// putOff arms task timer t, whose handler failed with cause, again under its id after a doubling wait and records its
// first failure (SCENARIOS WD-41). It returns the error that holds the project instead: a store fault, a drain, a
// timer without a task or a failure it cannot record.
func (s *Timers) putOff(ctx context.Context, t store.Timer, cause error) error {
	if t.TaskID == "" || errors.Is(cause, drain.ErrDraining) || store.IsFault(cause) {
		return cause
	}
	failed, err := s.d.Store.TaskEventsOfType(ctx, t.TaskID, model.EventTimerFailed)
	if err != nil {
		return errors.Join(cause, err)
	}
	known := slices.ContainsFunc(failed, func(ev model.Event) bool { return ev.Attrs[model.AttrTimerID] == t.ID })
	wait := RetryAfter
	if known {
		wait = min(max(2*t.DueAt.Sub(t.CreatedAt), RetryAfter), TimerRetryMax)
	}
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return errors.Join(cause, err)
	}
	// A handler that failed late may have armed its next look already.
	armed = slices.DeleteFunc(armed, func(a store.Timer) bool { return a.TaskID != t.TaskID || a.Kind != t.Kind })
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := disarm(ctx, tx, armed); err != nil {
			return err
		}
		if _, err := tx.ArmTimer(ctx, store.Timer{ID: t.ID, Project: t.Project, TaskID: t.TaskID, Kind: t.Kind,
			DueAt: s.d.Clock.Now().Add(wait)}); err != nil || known {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTimerFailed, Project: t.Project, TaskID: t.TaskID,
			Detail: fmt.Sprintf("%s timer failed: %s", t.Kind, strings.ReplaceAll(cause.Error(), "\n", "; ")),
			Attrs:  model.Attrs{model.AttrTimer: t.Kind, model.AttrTimerID: t.ID}})
		return err
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	s.logFor(t.Project, t.TaskID, "").ErrorContext(ctx, TimerFailedLog, "timer", t.Kind, "err", cause, "retry_in", wait)
	return nil
}
