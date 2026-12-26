package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// checkLiveness runs the liveness invariant for every project right after dispatch (SCENARIOS WD-14).
func (s *Timers) checkLiveness(ctx context.Context) error {
	for _, p := range s.host.projectList() {
		if s.host.errHeld(p.Name) {
			continue
		}
		if err := s.liveness(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// liveness records the wait kinds of p's queued tasks, paused or not, and checks the invariant of a running project.
func (s *Timers) liveness(ctx context.Context, p config.Project) error {
	in, open, err := s.livenessInput(ctx, p)
	if err != nil {
		if in.LaneUnreadable {
			if raiseErr := s.host.raiseFixBlocks(ctx, p, model.Evaluate(in)); raiseErr != nil {
				return errors.Join(err, raiseErr)
			}
		}
		return err
	}
	v := model.Evaluate(in)
	if err := s.host.recordQueueWaits(ctx, p, in, v); err != nil {
		return err
	}
	if s.host.paused(p.Name) {
		return nil
	}
	if err := s.host.noteFixLane(ctx, p, in); err != nil {
		return err
	}
	if err := s.host.raiseFixBlocks(ctx, p, v); err != nil {
		return err
	}
	if len(v.FixBlocked) > 0 {
		s.stalled[p.Name] = true
		return nil
	}
	if !v.Deadlock {
		delete(s.deadlocked, p.Name)
		if len(in.Ready) == 0 || in.Busy > 0 {
			delete(s.stalled, p.Name)
			return s.closeStalls(ctx, p, open)
		}
		return nil
	}
	if len(open) > 0 || (s.d.Owner == nil && s.deadlocked[p.Name]) {
		s.stalled[p.Name] = true
		return nil
	}
	return s.raiseDeadlock(ctx, p, v)
}

// raiseDeadlock logs every skipped ready task of the deadlocked project, asks the owner once and counts the alarm
// (SCENARIOS WD-14).
func (s *Timers) raiseDeadlock(ctx context.Context, p config.Project, v model.Liveness) error {
	for _, sk := range v.Skips {
		s.logFor(p.Name, sk.Task, "").WarnContext(ctx, "sched: ready task skipped", "reason", sk.Detail,
			"reason_class", string(sk.Class), "event", sk.Event, "live", sk.Live)
	}
	s.logFor(p.Name, "", "").ErrorContext(ctx, "sched: project deadlocked", "ready", len(v.Skips))
	if s.d.Owner != nil {
		q := stalledQuestion(p.Name, v.Skips[0].Task, deadlockText(p.Name, v.Skips), v.Skips[0].Action,
			deadlockKeepHint)
		if _, err := s.d.Owner.AskNote(ctx, q); err != nil {
			return fmt.Errorf("sched: ask the owner about the deadlocked project %s: %w", p.Name, err)
		}
	}
	s.stalled[p.Name], s.deadlocked[p.Name] = true, true
	s.d.Stats.StallAlarm()
	return nil
}

// readyInput returns the ready ones of tasks nobody picks for, and why no host takes the start of a ready task: its host
// is not up, or none of the project's hosts takes it now (LD-17).
func (s *Timers) readyInput(ctx context.Context, p config.Project, tasks []model.Task) ([]model.Task,
	map[model.TaskID]model.HostWait, error) {
	ready, err := s.d.Store.ReadyOf(ctx, tasks)
	if err != nil {
		return nil, nil, fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	waits, err := s.hostWaits(ctx, p, ready)
	if err != nil {
		return nil, nil, err
	}
	return slices.DeleteFunc(ready, func(t model.Task) bool { return s.host.isPicking(t.ID) }), waits, nil
}

// hostWaits is why no host takes each of the ready tasks that wait for one.
func (s *Timers) hostWaits(ctx context.Context, p config.Project, ready []model.Task) (map[model.TaskID]model.HostWait, error) {
	out := map[model.TaskID]model.HostWait{}
	for _, t := range ready {
		w, ok, err := s.host.hostWait(ctx, p, t)
		if err != nil {
			return nil, err
		}
		if ok {
			out[t.ID] = w
		}
	}
	return out, nil
}

// livenessInput reads what the invariant needs; an unreadable store is an error, never a verdict.
// It also returns the project's open stalled-loop questions.
func (s *Timers) livenessInput(ctx context.Context, p config.Project) (in model.LivenessInput,
	stalled []model.OwnerQuestion, err error) {
	in.Limits = limits(p)
	v, err := s.host.view(ctx, p)
	if err != nil {
		return in, nil, err
	}
	load, err := s.host.loadOf(ctx, p, v)
	if err != nil {
		return in, nil, err
	}
	in.Busy = load.busy
	if in.Ready, in.HostWaits, err = s.readyInput(ctx, p, v.tasks); err != nil {
		return in, nil, err
	}
	if in.Open, err = s.host.openPRsOf(ctx, p, v); err != nil {
		return in, nil, err
	}
	in.FixLane = fixLaneOf(v.tasks)
	in.LaneSlots = laneSlots(p)
	if in.LaneHolders, err = s.host.laneHolders(ctx, p, in.FixLane, ""); err != nil {
		return in, nil, err
	}
	if in.FixDepth, err = s.host.fixDepths(ctx, in.Ready, in.FixLane, in.LaneHolders); err != nil {
		return in, nil, err
	}
	in.NoSlot = load.free(p.MaxParallel+in.LaneSlots) == 0
	if in.Holds, err = s.d.Store.Holds(ctx, p.Name); err != nil {
		in.LaneUnreadable = true
		return in, nil, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	if err := s.host.markRedPRs(ctx, in.Open, v); err != nil {
		return in, nil, err
	}
	in.Tasks = v.tasks
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return in, nil, fmt.Errorf("sched: read the armed timers: %w", err)
	}
	in.CITimers = map[model.TaskID]bool{}
	for _, t := range timers {
		if t.Project == p.Name && t.Kind == TimerCIHold {
			in.CITimers[t.TaskID] = true
		}
	}
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return in, nil, fmt.Errorf("sched: read the open questions of %s: %w", p.Name, err)
	}
	for _, q := range qs {
		switch {
		case q.Project != p.Name:
		case q.Kind == model.QuestionStalled:
			stalled = append(stalled, q)
		default:
			in.Asked = true
		}
	}
	return in, stalled, nil
}

// deadlockText names the project, each skipped task with its reason class and event, and the recommended action.
func deadlockText(project string, skips []model.Skip) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Project %s is deadlocked: %d ready task(s), nothing runs and no reason clears by itself. ",
		project, len(skips))
	for i, sk := range skips {
		if i == stalledListMax {
			fmt.Fprintf(&b, "And %d more. ", len(skips)-i)
			break
		}
		fmt.Fprintf(&b, "%s is skipped: %s; %s reason, clears on %s, which nothing drives. ", sk.Task, sk.Detail,
			sk.Class, sk.Event)
	}
	fmt.Fprintf(&b, "Recommended: %s.", skips[0].Action)
	return b.String()
}
