package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// noteReading keeps what one gate read of the task saw, pending answers included, with the phase it gives. A read
// that says what the stored reading says writes nothing; a new phase appends one gate_phase event (SCENARIOS GH-84,
// GH-86, GH-88). readErr is the read's own failure; a read that reached no PR and failed nothing keeps the record.
func (s *Scheduler) noteReading(ctx context.Context, p string, id model.TaskID, pr int, base string, tap *ciTap,
	step gate.Step, readErr error) error {
	prev, had, err := s.d.Store.GateRecord(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	var r model.GateReading
	switch {
	case readErr != nil:
		r = gate.UnreadableReading(prev.Reading, readErr)
	case tap.ok:
		reviewing, err := s.hasLease(ctx, id, model.LeaseReview)
		if err != nil {
			return err
		}
		r = gate.NewReading(tap.held(), step.Result, base, reviewing, s.catchingUp[id])
	default:
		return nil
	}
	if had && prev.Reading.SameAs(r) {
		return nil
	}
	now := s.d.Clock.Now()
	if r.Backlog() {
		r.QueuedSince = now
		if had && prev.Reading.Backlog() && prev.Reading.Head == r.Head && !prev.Reading.QueuedSince.IsZero() {
			r.QueuedSince = prev.Reading.QueuedSince
		}
	}
	rec := model.GateRecord{TaskID: id, Phase: gate.ReadingPhase(r), Since: now, ReadAt: now, Reading: r}
	moved := !had || prev.Phase != rec.Phase
	if !moved {
		rec.Since = prev.Since
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetGateRecord(ctx, rec); err != nil || !moved {
			return err
		}
		ev := model.Event{Type: model.EventGatePhase, Project: p, TaskID: id,
			Detail: gate.Word(rec.Phase) + " #" + strconv.Itoa(pr), Attrs: model.Attrs{model.AttrGatePhase: string(rec.Phase)}}
		if r.Head != "" {
			ev.Detail += " at " + r.Head
			ev.Attrs[model.AttrHead] = r.Head
		}
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the gate phase of %s: %w", id, err)
	}
	return s.budgetOnReading(ctx, p, id)
}

// errReadRetried is the cause of a gate read that failed and is read again after a backoff.
var errReadRetried = errors.New("the forge answer was unreadable; fanin reads again")

// readFailure is the failure of one gate turn: its error, the final step's error, or a failed read the watcher
// retries; nil for a read that got an answer.
func readFailure(step gate.Step, err error) error {
	switch {
	case err != nil:
		return err
	case step.Err != nil:
		return step.Err
	case !step.Final && !step.RateLimitedUntil.IsZero():
		return fmt.Errorf("%w until %s: the gate reads again after the reset", forge.ErrRateLimited,
			step.RateLimitedUntil.UTC().Format(forge.RateLimitClockFormat))
	case !step.Final && (step.State.ReadErrors > 0 || step.State.NetworkFailures > 0):
		return fmt.Errorf("%w (%d failed reads, %d network failures)", errReadRetried, step.State.ReadErrors,
			step.State.NetworkFailures)
	}
	return nil
}

// gateWaiting keeps the wait of a gate step without a verdict and logs it.
func (s *Scheduler) gateWaiting(ctx context.Context, p config.Project, run model.Run, ref string, step gate.Step) error {
	prev := s.gates[run.TaskID]
	s.gates[run.TaskID] = step.State
	if !step.RateLimitedUntil.IsZero() {
		if err := s.startRateHold(ctx, p, run, step.RateLimitedUntil); err != nil {
			return err
		}
	}
	if step.Stopped != "" {
		if err := s.rerunStopped(ctx, p, run, step.Stopped); err != nil {
			return err
		}
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if step.Timer.Kind == gate.TimerWait && step.State.Waits != prev.Waits {
		log.InfoContext(ctx, GateWaits, "pr", ref, "wait", step.Result.Wait, "waits", step.State.Waits,
			"until", step.State.WaitEnds, "pending", step.Result.Pending)
	} else {
		log.DebugContext(ctx, gateReadsAgain, "pr", ref, "wait", step.Result.Wait, "pending", step.Result.Pending,
			"timer", step.Timer.Kind, "due", step.Timer.DueAt)
	}
	return nil
}
