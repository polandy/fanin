package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// armCIHolds arms the re-read timer of every active ci hold of project that has none (SCENARIOS MG-8).
func (s *Scheduler) armCIHolds(ctx context.Context, project string) error {
	holds, err := s.d.Store.Holds(ctx, project)
	if err != nil {
		return fmt.Errorf("sched: read the holds of %s: %w", project, err)
	}
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the armed timers: %w", err)
	}
	for _, h := range holds {
		if h.Kind != model.HoldCI || hasTimer(armed, h.FixTask, TimerCIHold) {
			continue
		}
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: project, TaskID: h.FixTask, Kind: TimerCIHold,
				DueAt: s.d.Clock.Now().Add(CIHoldRecheck)})
			return err
		})
		if err != nil {
			return fmt.Errorf("sched: arm the timer of ci hold %s: %w", h.ID, err)
		}
	}
	return nil
}

func hasTimer(timers []store.Timer, task model.TaskID, kind string) bool {
	for _, t := range timers {
		if t.TaskID == task && t.Kind == kind {
			return true
		}
	}
	return false
}

// fireCIHold re-reads the base branch of the ci hold whose fix task the timer names, off the loop; a timer
// without its hold is disarmed (SCENARIOS MG-8).
func (s *Scheduler) fireCIHold(ctx context.Context, p config.Project, t store.Timer) error {
	h, ok, err := s.activeCIHold(ctx, p.Name, t.TaskID)
	if err != nil {
		return err
	}
	if !ok {
		return s.rearm(ctx, t, time.Time{}, nil)
	}
	if err := s.rearm(ctx, t, s.d.Clock.Now().Add(CIHoldRecheck), nil); err != nil {
		return err
	}
	if s.d.BaseCI == nil || s.ciReading[h.ID] {
		return nil
	}
	s.ciReading[h.ID] = true
	log := s.logFor(p.Name, h.FixTask, "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		lifted, readErr, err := s.recheck(ctx, p, h)
		s.post(ctx, func(ctx context.Context) {
			delete(s.ciReading, h.ID)
			switch {
			case err != nil:
				s.failWith(ctx, log, fmt.Errorf("sched: re-read ci hold %s: %w", h.ID, err))
			case readErr != nil:
				s.ciUnreadable(ctx, p, h, readErr)
			case lifted:
				delete(s.ciUnread, h.ID)
			default:
				delete(s.ciUnread, h.ID)
				log.InfoContext(ctx, CIHoldStaysLog, "hold", h.ID)
			}
		})
	})
	return nil
}

// recheck lifts hold h when its fix merged, or, for a base hold, when the base head is green; readErr is an
// unreadable PR or base. A branches hold never reads the base (SCENARIOS FX-2).
func (s *Scheduler) recheck(ctx context.Context, p config.Project, h model.Hold) (lifted bool, readErr, err error) {
	merged, pr, readErr := s.fixMerged(ctx, h)
	if readErr != nil {
		return false, readErr, nil
	}
	if merged {
		lifted, err = s.liftBecause(ctx, p, h, fmt.Sprintf("%s%d", CIFixMergedNote, pr))
		return lifted, nil, err
	}
	if h.Scope == model.HoldScopeBranches {
		return false, nil, nil
	}
	head, readErr := s.d.BaseCI.BaseChecks(ctx, p)
	if readErr != nil {
		return false, readErr, nil
	}
	if v, _ := baseVerdict(head.Checks); v != ciGreen {
		return false, nil, nil
	}
	lifted, err = s.liftGreen(ctx, p, h, head.SHA)
	return lifted, nil, err
}

// ciUnreadable logs a failed re-read of hold h and tells the owner once until a read succeeds.
func (s *Scheduler) ciUnreadable(ctx context.Context, p config.Project, h model.Hold, err error) {
	log := s.logFor(p.Name, h.FixTask, "")
	log.WarnContext(ctx, CIUnreadLog, "hold", h.ID, "err", err)
	if s.ciUnread[h.ID] {
		return
	}
	s.ciUnread[h.ID] = true
	note := notify.Note{Project: p.Name, TaskID: h.FixTask, Text: fmt.Sprintf("%s hold %s: CI of %s unreadable: %v; "+
		"the hold stays until a read succeeds or 'fanin hold lift %s'", h.Kind, h.ID, p.Base, err, h.ID)}
	run := model.Run{TaskID: h.FixTask}
	s.goCounted(ctx, log, func(ctx context.Context) { s.note(ctx, log, run, note) })
}

// fixCancelled reads the base when the fix task of a standing ci hold was cancelled: green lifts the hold, else
// the owner is asked whether it stays (SCENARIOS MG-8).
func (s *Scheduler) fixCancelled(ctx context.Context, p config.Project, id model.TaskID) error {
	h, ok, err := s.activeCIHold(ctx, p.Name, id)
	if err != nil || !ok {
		return err
	}
	log := s.logFor(p.Name, id, "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		if s.d.BaseCI != nil {
			head, err := s.d.BaseCI.BaseChecks(ctx, p)
			if err != nil {
				log.WarnContext(ctx, CIUnreadLog, "hold", h.ID, "err", err)
			}
			if v, _ := baseVerdict(head.Checks); err == nil && v == ciGreen {
				if _, err := s.liftGreen(ctx, p, h, head.SHA); err != nil {
					log.ErrorContext(ctx, "sched: cannot lift the ci hold of a cancelled fix task", "hold", h.ID,
						"err", err)
				}
				return
			}
		}
		log.InfoContext(ctx, CIFixCancelledLog, "hold", h.ID)
		if s.d.Owner == nil {
			s.note(ctx, log, model.Run{TaskID: id}, notify.Note{Project: p.Name, TaskID: id, Text: fmt.Sprintf(
				"%s is cancelled; %s hold %s still stands: %s; 'fanin hold lift %s' lifts it", id, h.Kind, h.ID,
				h.Reason, h.ID)})
			return
		}
		if _, err := s.d.Owner.AskStuck(ctx, id); err != nil {
			log.ErrorContext(ctx, stuckAskFailed, "err", err)
		}
	})
	return nil
}

// fixMerged reports whether the PR of h's fix task is merged, whoever merged it; readErr is an unreadable PR.
func (s *Scheduler) fixMerged(ctx context.Context, h model.Hold) (merged bool, pr int, readErr error) {
	if s.d.CIFixes == nil {
		return false, 0, nil
	}
	fix, err := s.d.Store.Task(ctx, h.FixTask)
	if err != nil {
		return false, 0, fmt.Errorf("read the fix task %s: %w", h.FixTask, err)
	}
	if pr, err = s.taskPR(ctx, fix); err != nil || pr == 0 {
		return false, 0, err
	}
	p, ok := s.project(h.Project)
	if !ok {
		return false, 0, nil
	}
	merged, err = s.d.CIFixes.Merged(ctx, p, pr)
	if err != nil {
		return false, pr, fmt.Errorf("read PR #%d of the fix task %s: %w", pr, h.FixTask, err)
	}
	return merged, pr, nil
}
