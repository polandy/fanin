package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TimerReleaseHold reads the release PR of every release hold of a project; it has no task (SCENARIOS MG-31).
const TimerReleaseHold = "release_hold"

// ReleaseHoldRecheck is how often a project with a release hold reads its release PR (SCENARIOS MG-31).
const ReleaseHoldRecheck = 2 * time.Minute

// The lift causes, log line and reason of a release hold (SCENARIOS MG-31).
const (
	// ReleaseMergedNote ends the hold_lifted detail of a release hold whose PR merged, by fanind or anyone.
	ReleaseMergedNote = "release PR merged"
	// ReleaseClosedNote ends the hold_lifted detail of a release hold whose PR was closed unmerged.
	ReleaseClosedNote = "release PR closed unmerged"
	// ReleaseUnreadLog is logged when a release PR cannot be read; the hold stays until a read succeeds.
	ReleaseUnreadLog = "sched: release PR unreadable; the release hold stays"
	// ReleaseFreezeReason leads the reason of a release hold merge.release_freeze auto opened on the go.
	ReleaseFreezeReason = "release freeze: the owner's go on "
)

// releaseHolds are the active release holds of project.
func (s *Scheduler) releaseHolds(ctx context.Context, project string) ([]model.Hold, error) {
	holds, err := s.d.Store.Holds(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("sched: read the holds of %s: %w", project, err)
	}
	var out []model.Hold
	for _, h := range holds {
		if h.Kind == model.HoldRelease {
			out = append(out, h)
		}
	}
	return out, nil
}

// armHolds arms the re-read timers of the project's ci and release holds and holds its bot PRs.
func (s *Scheduler) armHolds(ctx context.Context, project string) error {
	if err := s.armCIHolds(ctx, project); err != nil {
		return err
	}
	if err := s.armReleaseHolds(ctx, project); err != nil {
		return err
	}
	p, ok := s.project(project)
	if !ok {
		return nil
	}
	return s.holdBots(ctx, p)
}

// armReleaseHolds arms the release PR timer of project when a release hold stands and none is armed.
func (s *Scheduler) armReleaseHolds(ctx context.Context, project string) error {
	holds, err := s.releaseHolds(ctx, project)
	if err != nil || len(holds) == 0 {
		return err
	}
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the armed timers: %w", err)
	}
	for _, t := range armed {
		if t.Project == project && t.Kind == TimerReleaseHold {
			return nil
		}
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: project, Kind: TimerReleaseHold,
			DueAt: s.d.Clock.Now().Add(ReleaseHoldRecheck)})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: arm the release hold timer of %s: %w", project, err)
	}
	return nil
}

// fireReleaseHold reads the release PR of each release hold of the project off the loop and lifts a hold whose PR
// is merged or closed; an unreadable PR keeps its hold. Without a release hold the timer is disarmed.
func (s *Scheduler) fireReleaseHold(ctx context.Context, p config.Project, t store.Timer) error {
	holds, err := s.releaseHolds(ctx, p.Name)
	if err != nil {
		return err
	}
	if len(holds) == 0 {
		return s.rearm(ctx, t, time.Time{}, nil)
	}
	if err := s.rearm(ctx, t, s.d.Clock.Now().Add(ReleaseHoldRecheck), nil); err != nil {
		return err
	}
	if s.d.PRs == nil || s.releaseReading[p.Name] {
		return nil
	}
	s.releaseReading[p.Name] = true
	log := s.logFor(p.Name, "", "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		ends := map[string]string{}
		var readErr error
		for _, h := range holds {
			pr, err := s.d.PRs.PRView(ctx, p, h.PR)
			if err != nil {
				readErr = errors.Join(readErr, fmt.Errorf("read PR #%d of release hold %s: %w", h.PR, h.ID, err))
				continue
			}
			switch pr.State {
			case forge.StateMerged:
				ends[h.ID] = ReleaseMergedNote
			case forge.StateClosed:
				ends[h.ID] = ReleaseClosedNote
			}
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.releaseReading, p.Name)
			if readErr != nil {
				log.WarnContext(ctx, ReleaseUnreadLog, "err", readErr)
			}
			for _, h := range holds {
				if why, ok := ends[h.ID]; ok {
					if err := s.liftRelease(ctx, h, why); err != nil {
						s.failWith(ctx, log, err)
					}
				}
			}
		})
	})
	return nil
}

// liftRelease lifts release hold h for why when it still stands; its hold_lifted starts the held merges again.
func (s *Scheduler) liftRelease(ctx context.Context, h model.Hold, why string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		holds, err := tx.Holds(ctx, h.Project)
		if err != nil {
			return err
		}
		for _, a := range holds {
			if a.ID == h.ID {
				return tx.LiftHoldBecause(ctx, h.ID, fmt.Sprintf("%s #%d", why, h.PR))
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("sched: lift release hold %s of %s: %w", h.ID, h.Project, err)
	}
	return nil
}

// releaseMerged lifts every release hold of the project that waits for the PR of the merged task id.
func (s *Scheduler) releaseMerged(ctx context.Context, p config.Project, id model.TaskID) error {
	holds, err := s.releaseHolds(ctx, p.Name)
	if err != nil || len(holds) == 0 {
		return err
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the merged task %s: %w", id, err)
	}
	pr, err := s.taskPR(ctx, task)
	if err != nil || pr == 0 {
		return err
	}
	for _, h := range holds {
		if h.PR != pr {
			continue
		}
		if err := s.liftRelease(ctx, h, ReleaseMergedNote); err != nil {
			return err
		}
	}
	return nil
}

// freezeOnGo opens a release hold on the PR of task under merge.release_freeze auto when the owner's go is for a
// release PR and no release hold waits for that PR yet.
func (s *Scheduler) freezeOnGo(ctx context.Context, p config.Project, task model.Task) error {
	if p.Merge.ReleaseFreeze != config.ReleaseFreezeAuto || task.Shape == model.ShapeAnalysis {
		return nil
	}
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", task.ID, err)
	}
	o, ok := model.HeldPR(task, runs)
	if !ok || o.PR == 0 ||
		!IsReleaseBranch(p, o.Branch) && model.MilestoneRole(task) != model.LabelMilestoneRelease {
		return nil
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		holds, err := tx.Holds(ctx, p.Name)
		if err != nil {
			return err
		}
		for _, h := range holds {
			if h.Kind == model.HoldRelease && h.PR == o.PR {
				return nil
			}
		}
		_, err = tx.SetHold(ctx, model.Hold{Project: p.Name, Kind: model.HoldRelease, PR: o.PR,
			Reason: fmt.Sprintf("%s#%d (%s)", ReleaseFreezeReason, o.PR, task.ID)})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: open the release hold of %s on #%d: %w", task.ID, o.PR, err)
	}
	return nil
}
