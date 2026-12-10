package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// EventAttempts is how often a store event's handler may fail before the event is quarantined (SCENARIOS FP-11).
const EventAttempts = 5

// QuarantineLog is logged for a quarantined store event.
const QuarantineLog = "sched: event quarantined"

// loadCursors reads each scheduled project's event cursor; a project without one starts at the last event.
func (s *Scheduler) loadCursors(ctx context.Context) error {
	stored, err := s.d.Store.EventCursors(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the event cursors: %w", err)
	}
	last, err := s.d.Store.LastEventSeq(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the event cursor: %w", err)
	}
	for _, p := range s.projects {
		seq, ok := stored[p.Name]
		if ok {
			s.savedCursors[p.Name] = seq
		} else {
			seq = last
		}
		s.cursors[p.Name] = seq
	}
	s.cursor = s.lowest(last)
	return nil
}

// lowest is the lowest project cursor, or read when no project is scheduled.
func (s *Scheduler) lowest(read int64) int64 {
	low, first := read, true
	for _, seq := range s.cursors {
		if first || seq < low {
			low, first = seq, false
		}
	}
	return low
}

// readEvents applies the store events after each project's cursor. A held project keeps its events for its retry;
// the others move on (SCENARIOS FP-10, FP-12).
func (s *Scheduler) readEvents(ctx context.Context) error {
	from := s.cursor
	blocked := map[string]bool{}
	for {
		evs, err := s.d.Store.EventsAfter(ctx, from, EventBatch)
		if err != nil {
			return fmt.Errorf("sched: read the events after %d: %w", from, err)
		}
		for _, ev := range evs {
			from = ev.Seq
			if _, ok := s.project(ev.Project); !ok || ev.Seq <= s.cursors[ev.Project] {
				continue
			}
			if s.errHeld(ev.Project) {
				blocked[ev.Project] = true
				continue
			}
			if err := s.applyEvent(ctx, ev); err != nil {
				if ctx.Err() != nil {
					return err
				}
				blocked[ev.Project] = true
				continue
			}
			s.cursors[ev.Project] = ev.Seq
		}
		if len(evs) < EventBatch {
			break
		}
	}
	for name, seq := range s.cursors {
		if !blocked[name] && seq < from {
			s.cursors[name] = from
		}
	}
	s.cursor = s.lowest(from)
	return s.checkBudgets(ctx)
}

// applyEvent applies ev. The attempt is counted in the store before the apply, so a crash during it counts. A
// failure holds ev's project; the EventAttempts-th failure quarantines ev instead.
func (s *Scheduler) applyEvent(ctx context.Context, ev model.Event) error {
	attempts, err := s.d.Store.BumpEventAttempt(ctx, ev.Project, ev.Seq)
	if err != nil {
		if ctx.Err() == nil {
			s.holdProject(ctx, ev.Project, s.logFor(ev.Project, ev.TaskID, ev.RunID), err)
		}
		return err
	}
	if attempts > EventAttempts {
		return s.quarantineHeld(ctx, ev, attempts, fmt.Errorf("sched: event %d crashed or failed %d times in a row", ev.Seq,
			attempts-1))
	}
	err = s.onStoreEvent(ctx, ev)
	if err == nil {
		// An applied event must not be applied again: a stale row is harmless, so a failed delete only logs.
		if cerr := s.d.Store.ClearEventFailure(ctx, ev.Seq); cerr != nil && ctx.Err() == nil {
			s.logFor(ev.Project, ev.TaskID, ev.RunID).WarnContext(ctx, "sched: clear event failure", "seq", ev.Seq,
				"err", cerr)
		}
		return nil
	}
	if ctx.Err() != nil {
		s.releaseAttempt(ctx, ev)
		return err
	}
	if errors.Is(err, drain.ErrDraining) {
		s.releaseAttempt(ctx, ev)
		s.holdProject(ctx, ev.Project, s.d.Log, err)
		return err
	}
	if rerr := s.d.Store.RecordEventError(ctx, ev.Seq, err.Error()); rerr != nil {
		err = errors.Join(err, rerr)
	}
	if attempts >= EventAttempts {
		return s.quarantineHeld(ctx, ev, attempts, err)
	}
	s.holdProject(ctx, ev.Project, s.logFor(ev.Project, ev.TaskID, ev.RunID), err)
	return err
}

// releaseAttempt gives back the attempt of ev that a stop or a drain hold cut short: it is no failure. A failed
// release only logs and leaves the attempt counted.
func (s *Scheduler) releaseAttempt(ctx context.Context, ev model.Event) {
	if err := s.d.Store.ReleaseEventAttempt(context.WithoutCancel(ctx), ev.Seq); err != nil {
		s.logFor(ev.Project, ev.TaskID, ev.RunID).WarnContext(ctx, "sched: release event attempt", "seq", ev.Seq, "err", err)
	}
}

// quarantineHeld quarantines ev; when that fails the project is held with the failure instead.
func (s *Scheduler) quarantineHeld(ctx context.Context, ev model.Event, attempts int, cause error) error {
	qerr := s.quarantine(ctx, ev, attempts, cause)
	if qerr == nil {
		return nil
	}
	if ctx.Err() == nil {
		s.holdProject(ctx, ev.Project, s.logFor(ev.Project, ev.TaskID, ev.RunID), qerr)
	}
	return qerr
}

// quarantine records ev as skipped together with its project's cursor past it and tells the owner (SCENARIOS
// FP-11).
func (s *Scheduler) quarantine(ctx context.Context, ev model.Event, attempts int, cause error) error {
	detail := fmt.Sprintf("event %d %s of run %q quarantined after %d failed attempts, skipped: %v", ev.Seq, ev.Type,
		ev.RunID, attempts, cause)
	prev := s.cursors[ev.Project]
	s.cursors[ev.Project] = ev.Seq
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventQuarantined, Project: ev.Project,
			TaskID: ev.TaskID, Detail: detail}); err != nil {
			return err
		}
		return tx.ClearEventFailure(ctx, ev.Seq)
	})
	if err != nil {
		s.cursors[ev.Project] = prev
		return fmt.Errorf("sched: quarantine event %d: %w", ev.Seq, err)
	}
	log := s.logFor(ev.Project, ev.TaskID, ev.RunID)
	log.ErrorContext(ctx, QuarantineLog, "seq", ev.Seq, "type", ev.Type, "err", cause)
	note := notify.Note{Project: ev.Project, TaskID: ev.TaskID, Text: detail}
	s.goCounted(ctx, log, func(ctx context.Context) { s.note(ctx, log, model.Run{TaskID: ev.TaskID}, note) })
	return nil
}

// failRun holds the project of the run whose step failed (SCENARIOS FP-12).
func (s *Scheduler) failRun(ctx context.Context, project string, run model.Run, err error) {
	s.holdProject(ctx, project, s.logFor(project, run.TaskID, run.ID), err)
}

// holdProject holds project for RetryAfter after a failed step of its own; the other projects move on (SCENARIOS
// FP-12). A stop by ctx is not logged.
func (s *Scheduler) holdProject(ctx context.Context, project string, log *slog.Logger, err error) {
	if ctx.Err() != nil {
		return
	}
	// The retry is due before the line is out: a reader of the line sees it armed.
	s.errHold[project] = s.reconcileBy(s.d.Clock.Now().Add(RetryAfter))
	if errors.Is(err, drain.ErrDraining) {
		return
	}
	log.ErrorContext(ctx, "sched: step failed, retrying", "project", project, "err", err, "retry_in", RetryAfter)
}

// errHeld reports whether a failed step holds project.
func (s *Scheduler) errHeld(project string) bool {
	_, ok := s.errHold[project]
	return ok
}

// cursorChanges returns the project cursors that differ from the stored ones.
func (s *Scheduler) cursorChanges() map[string]int64 {
	out := map[string]int64{}
	for name, seq := range s.cursors {
		if saved, ok := s.savedCursors[name]; !ok || saved != seq {
			out[name] = seq
		}
	}
	return out
}

// saveCursors stores the project cursors that moved since the last write.
func (s *Scheduler) saveCursors(ctx context.Context) error {
	cursors := s.cursorChanges()
	if len(cursors) == 0 {
		return nil
	}
	if err := s.d.Store.SaveEventCursors(ctx, cursors); err != nil {
		return fmt.Errorf("sched: write the event cursors: %w", err)
	}
	for project, seq := range cursors {
		s.savedCursors[project] = seq
	}
	return nil
}
