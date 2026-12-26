package sched

import (
	"cmp"
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The lines a drain leaves (SCENARIOS RP-16 to RP-18).
const (
	// DrainRefusedLog is logged when drain refuses the lease of an activity that would start.
	DrainRefusedLog = "sched: draining, background work not started"
	// DrainStartedDetail is the detail of the drain_started event.
	DrainStartedDetail = "fanind drains: no new work starts, work in flight runs to its end"
	// ActivityCutLog is logged for each activity the drain deadline canceled.
	ActivityCutLog = "sched: drain deadline passed, background work cut"
	// DrainedLog is logged when a stop's drain ends and the loop stops.
	DrainedLog = "sched: drained, loop stops"
	// DrainHeldLog is logged when a red gate's worker round waits for the drain to end (SCENARIOS RP-42).
	DrainHeldLog = "sched: draining, red gate's worker round waits for the drain to end"
)

// Refused is the number of leases drain refused.
func (s *Scheduler) Refused() int64 { return s.refused.Load() }

// refuseInDrain counts, logs and refuses the background work what of task id while fanind drains; nil otherwise.
func (s *Scheduler) refuseInDrain(ctx context.Context, p config.Project, id model.TaskID, what, subject string) error {
	if !s.d.Drain.On() {
		return nil
	}
	s.refused.Add(1)
	s.logFor(p.Name, id, "").InfoContext(ctx, DrainRefusedLog, "kind", what, "subject", subject)
	return drain.ErrDraining
}

// stopping reports whether the drain is part of a stop: then no new work starts at all, gate reads and merges
// included, so the stop ends once what is in flight did (SCENARIOS RP-41).
func (s *Scheduler) stopping() bool {
	select {
	case <-s.d.Drain.Stopping():
		return true
	default:
		return false
	}
}

// drainHolds reports whether a drain holds the worker round of gating run's red gate; a held round has its gate read
// again every SlotRepoll and starts once the drain ended (SCENARIOS RP-42).
func (s *Scheduler) drainHolds(ctx context.Context, p config.Project, run model.Run) (bool, error) {
	if !s.d.Drain.On() {
		delete(s.drainHeld, run.TaskID)
		return false, nil
	}
	if s.drainHeld[run.TaskID] == nil {
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, DrainHeldLog)
	}
	s.drainHeld[run.TaskID] = &slotWait{}
	s.gates[run.TaskID] = gate.State{}
	_, err := storeTimers{s.d.Store}.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerPoll,
		DueAt: s.d.Clock.Now().Add(SlotRepoll)})
	if err != nil {
		return false, fmt.Errorf("sched: read the gate of %s again while a drain holds its worker round: %w", run.TaskID, err)
	}
	return true, nil
}

// armDrainStart watches for the next drain while fanind does not drain (also after a cancel, SCENARIOS DP-13) and
// returns the channel that a verify hold or a cancel closes.
func (s *Scheduler) armDrainStart() <-chan struct{} {
	changed := s.d.Drain.Changed()
	if !s.d.Drain.On() {
		s.drainStart = s.d.Drain.Started()
	}
	return changed
}

// startDrain records the drain_started event once; a failed write is logged, the drain goes on.
func (s *Scheduler) startDrain(ctx context.Context) {
	if s.drainStart == nil {
		return
	}
	s.drainStart = nil
	if s.drains.since.IsZero() {
		s.drains.since = s.d.Clock.Now()
	}
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDrainStarted, Detail: DrainStartedDetail})
		return err
	})
	if err != nil {
		s.d.Log.ErrorContext(ctx, "sched: cannot record the drain start", "err", err)
	}
}

// drained reports whether a stop's drain is over: nothing is in flight, or the deadline passed and what was left
// is cut (SCENARIOS RP-17, RP-18).
func (s *Scheduler) drained(ctx context.Context) bool {
	if s.drainUntil.IsZero() {
		return false
	}
	if len(s.inflight) > 0 || len(s.spawning) > 0 || s.reaper.busy {
		if s.d.Clock.Now().Before(s.drainUntil) {
			return false
		}
		s.cutAll(ctx)
	}
	s.d.Log.InfoContext(ctx, DrainedLog)
	return true
}

// cutAll cancels every activity, worker start and reaper removal in flight and records each activity as cut; its lease
// stays for the next start to drop (SCENARIOS RP-18, SW-29).
func (s *Scheduler) cutAll(ctx context.Context) {
	for token, a := range s.inflight {
		l := a.lease
		s.logFor(l.Project, l.TaskID, "").WarnContext(ctx, ActivityCutLog, "kind", l.Kind, "subject", l.Subject)
		err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventActivityCut, Project: l.Project,
				TaskID: l.TaskID, Detail: fmt.Sprintf("%s %s cut by the drain deadline", l.Kind, l.Subject)})
			return err
		})
		if err != nil {
			s.logFor(l.Project, l.TaskID, "").ErrorContext(ctx, "sched: cannot record a cut activity", "err", err)
		}
		a.cancel()
		delete(s.inflight, token)
	}
	if s.reaper.claim != nil {
		s.d.Log.WarnContext(ctx, ActivityCutLog, "kind", activityReap, "subject", s.reaper.claim.locators)
		s.reaper.cancel()
	}
	for run, cancel := range s.spawning {
		s.d.Log.WarnContext(ctx, ActivityCutLog, "run_id", run)
		cancel()
	}
}

// beginStop sets the drain deadline once a stop is seen; it runs before the drain_started event is written.
func (s *Scheduler) beginStop() {
	select {
	case <-s.drainStop:
		s.drainStop = nil
		s.drainUntil = s.d.Clock.Now().Add(cmp.Or(s.d.Config.DrainTimeout.Std(), config.DefaultDrainTimeout))
	default:
	}
}

// drainAsked reports whether a drain or a stop was asked for that the loop has not begun yet.
func (s *Scheduler) drainAsked() bool {
	select {
	case <-s.drainStart:
		return true
	case <-s.drainStop:
		return true
	default:
		return false
	}
}

// stopAndDrain sets the drain deadline, then starts the drain.
func (s *Scheduler) stopAndDrain(ctx context.Context) {
	s.beginStop()
	s.startDrain(ctx)
}

// signalIdle beats the heartbeat and tells the waiter the loop is about to wait.
func (s *Scheduler) signalIdle() {
	s.d.Beat()
	s.d.Waiting()
}
