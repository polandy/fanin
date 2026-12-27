package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// armCIHolds arms the re-read timer of every active ci hold of project that has none (SCENARIOS MG-8).
func (s *GateControl) armCIHolds(ctx context.Context, project string) error {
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
func (s *GateControl) fireCIHold(ctx context.Context, p config.Project, t store.Timer) error {
	h, ok, err := s.host.activeCIHold(ctx, p.Name, t.TaskID)
	if err != nil {
		return err
	}
	if !ok {
		return s.host.rearm(ctx, t, time.Time{}, nil)
	}
	if err := s.host.rearm(ctx, t, s.d.Clock.Now().Add(CIHoldRecheck), nil); err != nil {
		return err
	}
	if s.d.BaseCI == nil || s.ciReading[h.ID] {
		return nil
	}
	s.ciReading[h.ID] = true
	log := s.logFor(p.Name, h.FixTask, "")
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		lifted, readErr, err := s.recheck(ctx, p, h)
		s.host.post(ctx, func(ctx context.Context) {
			delete(s.ciReading, h.ID)
			switch {
			case err != nil:
				s.host.failWith(ctx, log, fmt.Errorf("sched: re-read ci hold %s: %w", h.ID, err))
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
// unreadable PR or base. A hold that stays gets a new fix task when its adopted one is lost. A branches hold never
// reads the base (SCENARIOS FX-2).
func (s *GateControl) recheck(ctx context.Context, p config.Project, h model.Hold) (lifted bool, readErr, err error) {
	merged, pr, readErr := s.fixMerged(ctx, h)
	if readErr != nil {
		return false, readErr, nil
	}
	if merged {
		lifted, err = s.host.liftBecause(ctx, p, h, fmt.Sprintf("%s%d", CIFixMergedNote, pr))
		return lifted, nil, err
	}
	if h.Scope == model.HoldScopeBranches {
		return false, nil, nil
	}
	lifted, readErr, err = s.host.liftIfGreen(ctx, p, h)
	if lifted || readErr != nil || err != nil {
		return lifted, readErr, err
	}
	_, readErr, err = s.host.renewCIFix(ctx, p, h, false)
	return false, readErr, err
}

// ciUnreadable logs a failed re-read of hold h and tells the owner once until a read succeeds.
func (s *GateControl) ciUnreadable(ctx context.Context, p config.Project, h model.Hold, err error) {
	log := s.logFor(p.Name, h.FixTask, "")
	log.WarnContext(ctx, CIUnreadLog, "hold", h.ID, "err", err)
	if s.ciUnread[h.ID] {
		return
	}
	s.ciUnread[h.ID] = true
	text := fmt.Sprintf("merge stop %s of %s: the CI of %s is unreadable: %v; "+
		"the merge stop stays until a read succeeds or 'fanin hold lift %s'", h.ID, h.Kind, p.Base, err, h.ID)
	note := notify.Note{Project: p.Name, TaskID: h.FixTask, Text: text}
	run := model.Run{TaskID: h.FixTask}
	s.host.goCounted(ctx, log, func(ctx context.Context) { s.host.note(ctx, log, run, note) })
}

// fixCancelled reads the base when the fix task of a standing ci hold was cancelled: green lifts the hold, an
// adopted fix task is replaced now or by the timer, else the owner is asked whether the hold stays (SCENARIOS MG-8).
func (s *GateControl) fixCancelled(ctx context.Context, p config.Project, id model.TaskID) error {
	h, ok, err := s.host.activeCIHold(ctx, p.Name, id)
	if err != nil || !ok {
		return err
	}
	log := s.logFor(p.Name, id, "")
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		if s.d.BaseCI != nil {
			head, err := s.d.BaseCI.BaseChecks(ctx, p)
			if err != nil {
				log.WarnContext(ctx, CIUnreadLog, "hold", h.ID, "err", err)
			}
			if v, _ := baseVerdict(head.Checks); err == nil && v == ciGreen {
				if _, err := s.host.liftGreen(ctx, p, h, head); err != nil {
					log.ErrorContext(ctx, "sched: cannot lift the ci hold of a cancelled fix task", "hold", h.ID,
						"err", err)
				}
				return
			}
		}
		out, readErr, err := s.host.renewCIFix(ctx, p, h, true)
		if readErr != nil || err != nil {
			log.WarnContext(ctx, CIUnreadLog, "hold", h.ID, "err", errors.Join(readErr, err))
		}
		if out != renewNone {
			return
		}
		log.InfoContext(ctx, CIFixCancelledLog, "hold", h.ID)
		if s.d.Owner == nil {
			s.host.note(ctx, log, model.Run{TaskID: id}, notify.Note{Project: p.Name, TaskID: id, Text: fmt.Sprintf(
				"%s is cancelled; the merge stop %s (%s) still stands: %s; 'fanin hold lift %s' lifts it",
				id, h.ID, h.Kind, h.Reason, h.ID)})
			return
		}
		if _, err := s.d.Owner.AskStuck(ctx, id, model.StopGuard); err != nil {
			log.ErrorContext(ctx, stuckAskFailed, "err", err)
		}
	})
	return nil
}

// fixMerged reports whether the PR of h's fix task is merged, whoever merged it; readErr is an unreadable PR.
func (s *GateControl) fixMerged(ctx context.Context, h model.Hold) (merged bool, pr int, readErr error) {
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
	p, ok := s.host.project(h.Project)
	if !ok {
		return false, 0, nil
	}
	merged, err = s.d.CIFixes.Merged(ctx, p, pr)
	if err != nil {
		return false, pr, fmt.Errorf("read PR #%d of the fix task %s: %w", pr, h.FixTask, err)
	}
	return merged, pr, nil
}
