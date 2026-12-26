package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The details of the drain_ended event of a process drain, and of a verify hold that did not become one.
const (
	processDrainOver    = "process drain ended"
	processDrainExpired = "process drain ended past drain_timeout"
	verifyHoldOver      = "verify hold ended"
)

// verifyHoldDetail is the detail of the verify_hold_started event.
const verifyHoldDetail = "fanind holds new verify runs and pushes until those in flight end"

// defaultVerifyLimit bounds a verify hold of a project without push_verify_timeout.
const defaultVerifyLimit = 45 * time.Minute

// drainClock is the loop's view of the process drain (SCENARIOS WD-34).
type drainClock struct {
	// loaded is set once the drain a restart ended was recorded.
	loaded bool
	// since is when the drain that is on was first seen; floor when the newest one ended inside drain_timeout.
	since, floor time.Time
	// hold is set while the start of a verify hold is recorded and its end is not (SCENARIOS WD-39).
	hold bool
}

func (s *Scheduler) drainLimit() time.Duration {
	return cmp.Or(s.d.Config.DrainTimeout.Std(), config.DefaultDrainTimeout)
}

// processDrain reports whether this process drains, within drain_timeout of the drain's start.
func (s *Scheduler) processDrain() bool {
	if !s.d.Drain.On() {
		return false
	}
	now := s.d.Clock.Now()
	if s.drains.since.IsZero() {
		s.drains.since = now
	}
	return now.Before(s.drains.since.Add(s.drainLimit()))
}

// deployDrain reports whether a deploy drain holds, before its deadline.
func (s *Scheduler) deployDrain() bool {
	return !s.deployDrainUntil.IsZero() && s.d.Clock.Now().Before(s.deployDrainUntil)
}

// startsHeld reports whether a drain refuses every worker start now.
func (s *Scheduler) startsHeld() bool { return s.processDrain() || s.deployDrain() }

// syncDrain records the end of a process drain, canceled or ended by a restart, so budgets count anew from it, and
// both ends of a verify hold.
func (s *Scheduler) syncDrain(ctx context.Context) error {
	if !s.drains.loaded {
		if err := s.loadDrain(ctx); err != nil {
			return err
		}
		s.drains.loaded = true
	}
	if s.d.Drain.On() {
		s.processDrain()
		s.drains.hold = false // drain_started goes on from it
		return nil
	}
	if err := s.syncHold(ctx); err != nil {
		return err
	}
	if s.drains.since.IsZero() {
		return nil
	}
	return s.endProcessDrain(ctx)
}

// syncHold records the start of a verify hold, and its end by a cancel or a restart, which moves no state budget.
func (s *Scheduler) syncHold(ctx context.Context) error {
	stage, _ := s.d.Drain.Status()
	on := stage == drain.StageVerifyHold
	if on == s.drains.hold {
		return nil
	}
	ev := model.Event{Type: model.EventDrainEnded, Detail: verifyHoldOver}
	if on {
		ev = model.Event{Type: model.EventVerifyHoldStarted, Detail: verifyHoldDetail}
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record %s of the verify hold: %w", ev.Type, err)
	}
	s.drains.hold = on
	return nil
}

// loadDrain reads the newest process drain and verify hold: one without an end was ended by the restart.
func (s *Scheduler) loadDrain(ctx context.Context) error {
	newest := func(typ model.EventType, details ...string) (model.Event, error) {
		evs, err := s.d.Store.TaskEventsOfType(ctx, "", typ)
		if err != nil {
			return model.Event{}, fmt.Errorf("sched: read the %s events: %w", typ, err)
		}
		for _, ev := range slices.Backward(evs) {
			if slices.Contains(details, ev.Detail) {
				return ev, nil
			}
		}
		return model.Event{}, nil
	}
	started, err := newest(model.EventDrainStarted, DrainStartedDetail)
	if err != nil {
		return err
	}
	ended, err := newest(model.EventDrainEnded, processDrainOver, processDrainExpired)
	if err != nil {
		return err
	}
	held, err := newest(model.EventVerifyHoldStarted, verifyHoldDetail)
	if err != nil {
		return err
	}
	released, err := newest(model.EventDrainEnded, verifyHoldOver)
	if err != nil {
		return err
	}
	s.drains.hold = held.Seq > max(started.Seq, ended.Seq, released.Seq)
	if ended.Detail == processDrainOver {
		s.drains.floor = ended.At
	}
	if started.Seq > ended.Seq && s.drains.since.IsZero() {
		s.drains.since = started.At
	}
	return nil
}

func (s *Scheduler) endProcessDrain(ctx context.Context) error {
	now := s.d.Clock.Now()
	detail := processDrainOver
	if !now.Before(s.drains.since.Add(s.drainLimit())) {
		detail = processDrainExpired
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDrainEnded, Detail: detail})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the end of the drain: %w", err)
	}
	if detail == processDrainOver {
		s.drains.floor = now
	}
	s.drains.since = time.Time{}
	return nil
}

// verifying reports whether fanind runs a verify of run.
func (s *Scheduler) verifying(run model.RunID) bool {
	return slices.Contains(s.d.Drain.Verifying(), string(run))
}

// budgetHold says why the budget of phase does not count now, "" while it does; overdue marks a verify past its own
// limit, whose budget counts from the report again.
func (s *Scheduler) budgetHold(p config.Project, f budgetFacts, phase model.BudgetPhase,
	since time.Time) (hold model.BudgetHold, overdue bool) {
	red := f.hasVerdict && f.verdict.State == model.VerdictRed
	drained := false
	switch phase {
	case model.PhaseReported:
		if s.verifying(f.runID) {
			limit := cmp.Or(p.PushVerifyTimeout.Std(), defaultVerifyLimit)
			if s.d.Clock.Now().Before(since.Add(limit)) {
				return model.BudgetHeldVerify, false
			}
			return "", true
		}
		drained = s.processDrain()
	case model.PhaseReviewStart:
		drained = s.processDrain()
	case model.PhaseGateRead:
		drained = s.stopping() && s.processDrain()
	case model.PhaseQueuedBlocked:
		drained = s.startsHeld()
	case model.PhaseCIPending:
		drained = red && s.processDrain()
		if !drained && red && s.slotWaits[f.task.ID] != nil {
			return model.BudgetHeldSlot, false
		}
	}
	if drained {
		return model.BudgetHeldDrain, false
	}
	return "", false
}

// countsFrom is where the budget of phase counts from: since, or later the end of the hold or drain that stood it
// still. A queued_blocked wait is not moved by a drain: its blocker is not the drain.
func (s *Scheduler) countsFrom(f budgetFacts, phase model.BudgetPhase, since time.Time) time.Time {
	from := later(since, s.budgets.heldAt[f.task.ID])
	switch {
	case phase == model.PhaseReported, phase == model.PhaseGateRead, phase == model.PhaseReviewStart,
		phase == model.PhaseCIPending && f.hasVerdict && f.verdict.State == model.VerdictRed:
		return later(from, s.drains.floor)
	}
	return from
}

// waitDriver names what fanind itself keeps the task waiting for: its verify or the drain; "" for neither.
func (s *Scheduler) waitDriver(t model.Task, runs []model.Run) model.DriverKind {
	var run model.Run
	if len(runs) > 0 {
		run = runs[len(runs)-1]
	}
	reported := t.State == model.TaskRunning && run.State == model.RunReported
	switch {
	case reported && s.verifying(run.ID):
		return model.DriverVerify
	case (reported || t.State == model.TaskGating) && s.processDrain():
		return model.DriverDrain
	}
	return ""
}
