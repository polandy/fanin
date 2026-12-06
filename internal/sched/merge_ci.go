package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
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
	// CIHoldSkippedLog is logged when a red base head already had a ci hold that was lifted.
	CIHoldSkippedLog = "sched: no ci hold, this red base head had one that was lifted"
	// CIFixAdoptedLog is logged when a new ci hold takes an existing task as its fix task.
	CIFixAdoptedLog = "sched: ci hold adopts an existing fix task"
	// CIFixMergedNote is the cause of a lift by a fix PR merged outside fanind, ahead of the PR number.
	CIFixMergedNote = "fix PR merged #"
	// CIFixNothingDetail leads the detail of a fix task that reported nothing while its ci hold stands.
	CIFixNothingDetail = "ci fix found no code defect, hold stays: "
	// MergedOutsideDetail leads the detail of a task whose PR was merged outside fanind, ahead of the PR number.
	MergedOutsideDetail = "merged outside fanind: #"
	// CIHealingMergeLog is logged when a green PR merges under a ci hold whose red head no code fix can clear.
	CIHealingMergeLog = "sched: healing merge under the ci hold, its fix task found no code defect"
	// ciTitleTests is how many test names the title of a ci fix task carries.
	ciTitleTests = 3
	// CIFixGuide ends the prompt of a ci fix task: how to land a fix that is no code change.
	CIFixGuide = "\n\nIf the red is not a code defect (a check that reads only the head commit of the base branch, " +
		"say a commit trailer), do not report nothing: land a legitimate commit of your own as your PR, for example " +
		"a dated docs note recording the missing decision, with the trailers the check wants. fanind merges the fix " +
		"PR under the hold once its gate is green."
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

// nothingReported ends a run that reported nothing; the fix task of a standing ci hold goes to the owner instead and
// keeps the hold, as no later merge may be what turns the base green (SCENARIOS MG-8).
func (s *Scheduler) nothingReported(ctx context.Context, p config.Project, run model.Run, text string) error {
	_, fixing, err := s.activeCIHold(ctx, p.Name, run.TaskID)
	if err != nil {
		return err
	}
	if fixing {
		return s.askOwner(ctx, p, run, CIFixNothingDetail+text)
	}
	return s.closeAnalysis(ctx, p, run, IdleDetail+text)
}

// ciHoldFixedBy returns the ci hold this task's merge lifts, or "".
func (s *Scheduler) ciHoldFixedBy(ctx context.Context, j mergeJob) (string, error) {
	h, ok, err := s.activeCIHold(ctx, j.p.Name, j.run.TaskID)
	if err != nil || !ok {
		return "", err
	}
	return h.ID, nil
}

// baseCI reads the base branch before a merge, not for the fix task of a hold (fixFor): a green head lifts a
// standing ci hold, a red one sets a hold with a fix task, and an unreadable read goes to the owner. A head red
// on merge.head_only_checks alone opens no hold and lets the merge through a standing one: only a merge can turn
// those checks green (SCENARIOS MG-8).
func (s *Scheduler) baseCI(ctx context.Context, j mergeJob, fixFor string) (end mergeEnd, stop, through bool) {
	if s.d.BaseCI == nil || fixFor != "" {
		return mergeEnd{}, false, false
	}
	head, err := s.d.BaseCI.BaseChecks(ctx, j.p)
	if err != nil {
		return mergeEnd{owner: fmt.Sprintf("%s%s: CI of %s unreadable: %v", MergeErrorDetail, j.ref(), j.p.Base,
			err)}, true, false
	}
	h, held, err := s.activeCIHold(ctx, j.p.Name, "")
	if err != nil {
		return mergeEnd{err: err}, true, false
	}
	verdict, red := baseVerdict(head.Checks)
	headOnly := verdict == ciRed && onlyHeadChecks(j.p, red)
	if held && verdict == ciRed && !headOnly {
		heal, err := s.healsRed(ctx, h, head.SHA)
		if err != nil {
			return mergeEnd{err: err}, true, false
		}
		if heal {
			s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, CIHealingMergeLog, "hold", h.ID, "sha", head.SHA)
			return mergeEnd{}, false, true
		}
	}
	switch {
	case held && verdict == ciGreen:
		if _, err := s.liftGreen(ctx, j.p, h, head.SHA); err != nil {
			return mergeEnd{err: err}, true, false
		}
	case !held && verdict == ciRed && !headOnly:
		if end, stop := s.openCIHold(ctx, j, head.SHA, red); stop {
			return end, true, false
		}
	}
	return mergeEnd{}, false, headOnly
}

// healsRed reports whether a merge may heal hold h: its fix task reported nothing and the base is still on the red
// head the hold opened for, so a merge that leaves it red keeps the hold and the next merge (SCENARIOS MG-18).
func (s *Scheduler) healsRed(ctx context.Context, h model.Hold, sha string) (bool, error) {
	if h.BaseSHA == "" || h.BaseSHA != sha {
		return false, nil
	}
	runs, err := s.d.Store.Runs(ctx, h.FixTask)
	if err != nil {
		return false, fmt.Errorf("read the runs of the fix task %s: %w", h.FixTask, err)
	}
	n := len(runs)
	return n > 0 && runs[n-1].Result != nil && runs[n-1].Result.Kind == model.ResultNothing, nil
}

// onlyHeadChecks reports whether every check of red is one of p's merge.head_only_checks.
func onlyHeadChecks(p config.Project, red []string) bool {
	return len(red) > 0 && !slices.ContainsFunc(red, func(n string) bool {
		return !slices.Contains(p.Merge.HeadOnlyChecks, n)
	})
}

// setCIHold opens the ci hold of the red base head sha on fix, or on a new fix task when fix is empty, in one
// transaction; it returns the fix task the hold points at.
func (s *Scheduler) setCIHold(ctx context.Context, p config.Project, red []string, sha string,
	fix model.TaskID) (model.TaskID, error) {
	title := CIFixTitle + p.Base + ": " + strings.Join(red, ", ")
	held := fix
	taskTitle, text := title, title+CIFixGuide
	if fix == "" {
		d := s.baseFailLog(ctx, p, sha)
		if tests := d.Tests(); len(tests) > 0 {
			taskTitle += " (" + strings.Join(tests[:min(len(tests), ciTitleTests)], ", ") + ")"
		}
		text = taskTitle
		if d.Jobs != nil || d.Unreadable != "" {
			text += "\n\n" + d.Render(digest.MaxBytes)
		}
		text += CIFixGuide
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		id := fix
		if id == "" {
			var err error
			if id, err = tx.NextTaskID(ctx, p.Name); err != nil {
				return err
			}
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: taskTitle,
				Prompt: text, OwnerTask: true}); err != nil {
				return err
			}
		}
		_, err := tx.SetHold(ctx, model.Hold{Project: p.Name, Kind: model.HoldCI, Reason: title, FixTask: id,
			BaseSHA: sha})
		held = id
		return err
	})
	if err != nil {
		return "", fmt.Errorf("set the ci hold of %s: %w", p.Name, err)
	}
	return held, nil
}

// liftGreen lifts ci hold h on the green base head sha (SCENARIOS MG-8).
func (s *Scheduler) liftGreen(ctx context.Context, p config.Project, h model.Hold, sha string) (bool, error) {
	return s.liftBecause(ctx, p, h, p.Base+CIGreenNote+sha)
}

// liftBecause lifts ci hold h for why, cancels its fix task and every other fix task of the project that has not
// started, and nudges every live worker but the fix task; lifted is false when the hold was already gone (SCENARIOS MG-8).
func (s *Scheduler) liftBecause(ctx context.Context, p config.Project, h model.Hold, why string) (bool, error) {
	dupes, err := s.openFixCandidates(ctx, p.Name)
	if err != nil {
		return false, err
	}
	lifted := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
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
		detail := fmt.Sprintf("%s hold %s lifted: %s%s", h.Kind, h.ID, why, FixNotNeeded)
		ids := []model.TaskID{h.FixTask}
		for _, t := range dupes {
			if strings.HasPrefix(t.Title, CIFixTitle) && t.ID != h.FixTask {
				ids = append(ids, t.ID)
			}
		}
		for _, id := range ids {
			fix, err := tx.Task(ctx, id)
			if err != nil {
				return err
			}
			if fix.State != model.TaskQueued {
				continue
			}
			if err := tx.SetTaskState(ctx, id, model.TaskCanceled, detail); err != nil {
				return err
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskCancelled, Project: p.Name, TaskID: id,
				Detail: detail}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("lift ci hold %s of %s: %w", h.ID, p.Name, err)
	}
	if !lifted {
		return false, nil
	}
	log := s.logFor(p.Name, h.FixTask, "")
	sent, lost, err := s.nudgeCIFixed(ctx, p, h.FixTask)
	if err != nil {
		return true, err
	}
	for _, l := range lost {
		log.WarnContext(ctx, "sched: "+l)
	}
	log.InfoContext(ctx, "sched: ci hold lifted", "hold", h.ID, "why", why, "nudged", sent)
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
				TaskID: r.TaskID, RunID: r.ID, Detail: string(prompt.NudgeCIFixed),
				Attrs: model.Attrs{model.AttrKind: string(model.NudgeKindCIFixed)}})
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

// mergeHeld records a merge a hold pauses, but for a ci hold when ciThrough; held is false when nothing holds it
// or the holds are unreadable.
func (s *Scheduler) mergeHeld(ctx context.Context, j mergeJob, ciThrough bool) (mergeEnd, bool) {
	h, ok, err := s.d.Store.MergeHoldThrough(ctx, j.p.Name, j.run.TaskID, ciThrough)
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
	return mergeEnd{held: true, heldWhy: detail}, true
}
