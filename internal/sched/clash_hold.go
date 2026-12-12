package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// ClashNudges is how many clash nudges one task gets; the next report of an unrenumbered file hands the task over.
const ClashNudges = 3

// clashRecorded reports whether the task has a clash on record that no later clash wait ended.
func clashRecorded(evs []model.Event) bool {
	return clashNoteOf(evs) != "" && !clashWaiting(evs)
}

// clashHold goes on with a report of PR pr through release only when its task carries no clash still on the
// branch; else the run gets nudge-clash again at once, with no gate and no CI (SCENARIOS CH-46). An unreadable
// listing lets the report go on: the merge-time backstop (CH-37) still stops the clash.
func (s *Scheduler) clashHold(ctx context.Context, p config.Project, task model.Task, run model.Run, pr int,
	release func(model.Run) error) error {
	held, err := s.clashHeld(ctx, p, task, run, pr, release)
	if err != nil || held {
		return err
	}
	return release(run)
}

// clashHeld reads the clashes of PR pr in the background when its task has one on record; held says the read is
// out and the caller goes no further.
func (s *Scheduler) clashHeld(ctx context.Context, p config.Project, task model.Task, run model.Run, pr int,
	release func(model.Run) error) (bool, error) {
	if s.d.Clashes == nil {
		return false, nil
	}
	evs, err := s.d.Store.Events(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of %s: %w", task.ID, err)
	}
	if !clashRecorded(evs) {
		return false, nil
	}
	log := s.logFor(p.Name, task.ID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		notes, err := s.clashRead(ctx, p, pr)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, task.ID) {
				return
			}
			if err != nil {
				log.WarnContext(ctx, "sched: clash hold check failed, gating", "pr", pr, "err", err)
				err = s.clashRelease(ctx, run, release)
			} else {
				err = s.clashHoldRead(ctx, p, task, run, pr, notes, release)
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: hold #%d of %s for its clash: %w", pr, task.ID, err))
			}
		})
	})
	return true, nil
}

// clashHoldRead nudges the run for a clash its PR still has, else lets the report take its normal way.
func (s *Scheduler) clashHoldRead(ctx context.Context, p config.Project, task model.Task, run model.Run, pr int,
	notes []clashNote, release func(model.Run) error) error {
	i := slices.IndexFunc(notes, func(n clashNote) bool {
		return n.c.Yield.PR == pr && n.c.Yield.Task == task.ID && len(n.wait) == 0
	})
	if i < 0 {
		return s.clashRelease(ctx, run, release)
	}
	n, err := s.nudgesOf(ctx, task.ID, prompt.NudgeClash)
	if err != nil {
		return err
	}
	if n >= ClashNudges {
		return s.clashNudgeText(ctx, p, task.ID, notes[i].text())
	}
	now := s.d.Clock.Now()
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(prompt.NudgeClash)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: send %s back to work for its clash: %w", task.ID, err)
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, prompt.NudgeClash, prompt.Vars{Hint: notes[i].text()}, nil, nil)
}

// clashRelease goes on with the report the hold kept back, if its run still stands reported.
func (s *Scheduler) clashRelease(ctx context.Context, run model.Run, release func(model.Run) error) error {
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	if cur.State != model.RunReported || cur.Result == nil {
		return nil
	}
	return release(cur)
}
