package sched

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// CIHoldRecheck is how often a ci hold re-reads its base branch (SCENARIOS MG-8).
const CIHoldRecheck = 5 * time.Minute

// The texts of a ci hold that follows its base branch (SCENARIOS MG-8).
const (
	// CIGreenNote sits between the base branch and the head SHA in the cause of a green lift.
	CIGreenNote = " green at "
	// FixNotNeeded ends the detail of an unstarted fix task a green lift cancels.
	FixNotNeeded = ", fix not needed"
	// CIHoldStaysLog is logged when a re-read finds the base of a ci hold not green.
	CIHoldStaysLog = "sched: ci hold stays, the base branch is not green"
	// CIUnreadLog is logged when a ci hold cannot re-read its base branch.
	CIUnreadLog = "sched: CI of the base branch unreadable; the ci hold stays"
	// CIFixCancelledLog is logged when the fix task of a ci hold is cancelled while its base is not green.
	CIFixCancelledLog = "sched: fix task cancelled while its ci hold stands; asking the owner"
)

// ciVerdict is what the checks on the head of a base branch say.
type ciVerdict int

// The verdicts of a base head: unsettled is neither red nor green, as with a pending or cancelled check.
const (
	ciUnsettled ciVerdict = iota
	ciRed
	ciGreen
)

// baseVerdict judges the newest completed run of each check name; red names the failed checks (SCENARIOS MG-8).
func baseVerdict(checks []forge.Check) (verdict ciVerdict, red []string) {
	newest := map[string]forge.Check{}
	var names []string
	pending := false
	for _, c := range checks {
		if c.State == forge.CheckPending {
			pending = true
			continue
		}
		old, seen := newest[c.Name]
		if !seen {
			names = append(names, c.Name)
		}
		if !seen || !c.UpdatedAt.Before(old.UpdatedAt) {
			newest[c.Name] = c
		}
	}
	green, success := true, false
	for _, n := range names {
		switch newest[n].State {
		case forge.CheckFailure:
			red = append(red, n)
		case forge.CheckSuccess:
			success = true
		case forge.CheckSkipped:
		default:
			green = false
		}
	}
	switch {
	case len(red) > 0:
		return ciRed, red
	case green && success && !pending:
		return ciGreen, nil
	}
	return ciUnsettled, nil
}

// activeCIHold returns the active ci hold of project whose fix task is task; ok is false when there is none.
func (s *Scheduler) activeCIHold(ctx context.Context, project string, task model.TaskID) (model.Hold, bool, error) {
	holds, err := s.d.Store.Holds(ctx, project)
	if err != nil {
		return model.Hold{}, false, fmt.Errorf("read the holds of %s: %w", project, err)
	}
	for _, h := range holds {
		if h.Kind == model.HoldCI && (task == "" || h.FixTask == task) {
			return h, true, nil
		}
	}
	return model.Hold{}, false, nil
}

// ciHoldFixedBy returns the ci hold this task's merge lifts, or "".
func (s *Scheduler) ciHoldFixedBy(ctx context.Context, j mergeJob) (string, error) {
	h, ok, err := s.activeCIHold(ctx, j.p.Name, j.run.TaskID)
	if err != nil || !ok {
		return "", err
	}
	return h.ID, nil
}

// baseCI reads the base branch before a merge: a green head lifts a standing ci hold, a red one sets a hold with a
// fix task, and an unreadable read goes to the owner (SCENARIOS MG-8).
func (s *Scheduler) baseCI(ctx context.Context, j mergeJob) (mergeEnd, bool) {
	if s.d.BaseCI == nil {
		return mergeEnd{}, false
	}
	head, err := s.d.BaseCI.BaseChecks(ctx, j.p)
	if err != nil {
		return mergeEnd{owner: fmt.Sprintf("%s%s: CI of %s unreadable: %v", MergeErrorDetail, j.ref(), j.p.Base,
			err)}, true
	}
	h, held, err := s.activeCIHold(ctx, j.p.Name, "")
	if err != nil {
		return mergeEnd{err: err}, true
	}
	verdict, red := baseVerdict(head.Checks)
	switch {
	case held && verdict == ciGreen:
		if _, err := s.liftGreen(ctx, j.p, h, head.SHA); err != nil {
			return mergeEnd{err: err}, true
		}
	case !held && verdict == ciRed:
		if err := s.setCIHold(ctx, j.p, red); err != nil {
			return mergeEnd{err: err}, true
		}
	}
	return mergeEnd{}, false
}

// setCIHold creates the fix task of a red base branch and the ci hold it lifts, in one transaction.
func (s *Scheduler) setCIHold(ctx context.Context, p config.Project, red []string) error {
	title := CIFixTitle + p.Base + ": " + strings.Join(red, ", ")
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		id, err := tx.NextTaskID(ctx, p.Name)
		if err != nil {
			return err
		}
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: title,
			Prompt: title, OwnerTask: true}); err != nil {
			return err
		}
		_, err = tx.SetHold(ctx, model.Hold{Project: p.Name, Kind: model.HoldCI, Reason: title, FixTask: id})
		return err
	})
	if err != nil {
		return fmt.Errorf("set the ci hold of %s: %w", p.Name, err)
	}
	return nil
}

// liftGreen lifts ci hold h on the green base head sha, cancels its fix task when it has not started and nudges
// every live worker; lifted is false when the hold was already gone (SCENARIOS MG-8).
func (s *Scheduler) liftGreen(ctx context.Context, p config.Project, h model.Hold, sha string) (bool, error) {
	why := p.Base + CIGreenNote + sha
	lifted := false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		holds, err := tx.Holds(ctx, p.Name)
		if err != nil {
			return err
		}
		lifted = false
		for _, a := range holds {
			lifted = lifted || a.ID == h.ID
		}
		if !lifted {
			return nil
		}
		if err := tx.LiftHoldBecause(ctx, h.ID, why); err != nil {
			return err
		}
		fix, err := tx.Task(ctx, h.FixTask)
		if err != nil || fix.State != model.TaskQueued {
			return err
		}
		detail := fmt.Sprintf("%s hold %s lifted: %s%s", h.Kind, h.ID, why, FixNotNeeded)
		if err := tx.SetTaskState(ctx, fix.ID, model.TaskCanceled, detail); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskCancelled, Project: p.Name, TaskID: fix.ID,
			Detail: detail})
		return err
	})
	if err != nil {
		return false, fmt.Errorf("lift ci hold %s of %s: %w", h.ID, p.Name, err)
	}
	if !lifted {
		return false, nil
	}
	log := s.logFor(p.Name, h.FixTask, "")
	sent, lost, err := s.nudgeCIFixed(ctx, p, "")
	if err != nil {
		return true, err
	}
	for _, l := range lost {
		log.WarnContext(ctx, "sched: "+l)
	}
	log.InfoContext(ctx, "sched: ci hold lifted", "hold", h.ID, "sha", sha, "nudged", sent)
	return true, nil
}

// ciFixed nudges the project's other live workers after the fix task's merge lifted hold; the returned lift line
// names every failed nudge (SCENARIOS MG-8).
func (s *Scheduler) ciFixed(ctx context.Context, j mergeJob, hold string) (string, error) {
	sent, lost, err := s.nudgeCIFixed(ctx, j.p, j.run.TaskID)
	if err != nil {
		return "", err
	}
	line := liftNote + hold + " lifted"
	if len(sent) > 0 {
		line += ", nudged " + strings.Join(sent, ", ")
	}
	if len(lost) > 0 {
		line += "; " + strings.Join(lost, "; ")
	}
	return line, nil
}

// nudgeCIFixed tells every live worker of p but except's that the base is fixed; it returns the agents told and a
// line per failed nudge.
func (s *Scheduler) nudgeCIFixed(ctx context.Context, p config.Project, except model.TaskID) (sent, lost []string,
	err error) {
	runs, err := s.liveRuns(ctx, p.Name, except)
	if err != nil {
		return nil, nil, err
	}
	text, err := prompt.Render(prompt.NudgeCIFixed, prompt.Vars{Repo: p.Path, Base: p.Base})
	if err != nil {
		return nil, nil, fmt.Errorf("render %s: %w", prompt.NudgeCIFixed, err)
	}
	for _, r := range runs {
		if err := s.d.Runtime.Prompt(ctx, handle(p.Name, r), text); err != nil {
			lost = append(lost, fmt.Sprintf("%s%s failed: %v", NudgeFailedDetail, r.Worker.Agent, err))
			continue
		}
		sent = append(sent, r.Worker.Agent)
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: p.Name,
				TaskID: r.TaskID, RunID: r.ID, Detail: string(prompt.NudgeCIFixed)})
			return err
		})
		if err != nil {
			return nil, nil, fmt.Errorf("record the nudge of %s: %w", r.ID, err)
		}
	}
	return sent, lost, nil
}

// liveRuns are the working or stalled runs of the project's tasks but except.
func (s *Scheduler) liveRuns(ctx context.Context, project string, except model.TaskID) ([]model.Run, error) {
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the open tasks: %w", err)
	}
	var out []model.Run
	for _, t := range tasks {
		if t.Project != project || t.ID == except || t.State != model.TaskRunning {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return nil, fmt.Errorf("read the runs of %s: %w", t.ID, err)
		}
		if n := len(runs); n > 0 && (runs[n-1].State == model.RunWorking || runs[n-1].State == model.RunStalled) {
			out = append(out, runs[n-1])
		}
	}
	return out, nil
}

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
	safego.Go(ctx, log, func(ctx context.Context) {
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

// recheck reads the base of hold h off the loop and lifts h when the head is green; readErr is an unreadable base.
func (s *Scheduler) recheck(ctx context.Context, p config.Project, h model.Hold) (lifted bool, readErr, err error) {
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
	safego.Go(ctx, log, func(ctx context.Context) { s.note(ctx, log, run, note) })
}

// fixCancelled reads the base when the fix task of a standing ci hold was cancelled: green lifts the hold, else
// the owner is asked whether it stays (SCENARIOS MG-8).
func (s *Scheduler) fixCancelled(ctx context.Context, p config.Project, id model.TaskID) error {
	h, ok, err := s.activeCIHold(ctx, p.Name, id)
	if err != nil || !ok {
		return err
	}
	log := s.logFor(p.Name, id, "")
	safego.Go(ctx, log, func(ctx context.Context) {
		if s.d.BaseCI != nil {
			head, err := s.d.BaseCI.BaseChecks(ctx, p)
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

// mergeHeld records a merge a hold pauses; held is false when nothing holds it or the holds are unreadable.
func (s *Scheduler) mergeHeld(ctx context.Context, j mergeJob) (mergeEnd, bool) {
	h, ok, err := s.d.Store.MergeHold(ctx, j.p.Name, j.run.TaskID)
	if err != nil {
		return mergeEnd{err: fmt.Errorf("read the holds of %s: %w", j.p.Name, err)}, true
	}
	if !ok {
		return mergeEnd{}, false
	}
	detail := fmt.Sprintf("%s%s%s(%s hold %s: %s) (worker %s still open)", PausedDetail, j.ref(), MergeHeldNote,
		h.Kind, h.ID, h.Reason, j.run.Worker.Agent)
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMergeHeld, Project: j.p.Name,
			TaskID: j.run.TaskID, RunID: j.run.ID, Detail: detail})
		return err
	})
	if err != nil {
		return mergeEnd{err: fmt.Errorf("record the held merge of %s: %w", j.run.TaskID, err)}, true
	}
	s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, "sched: "+detail)
	return mergeEnd{held: true}, true
}
