package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// The texts of a ci hold whose base turned green without its fix (SCENARIOS MG-35).
const (
	// CIOlderGreenLog is logged when the base reads green on a head whose checks all ended before the hold opened.
	CIOlderGreenLog = "sched: ci hold stays, the green base head is older than its red head"
	// CIRedGoneDetail leads the detail of a fix task that reported nothing once its red base is green again.
	CIRedGoneDetail = "ci fix not needed, the red base is green again: "
	// CIFixPROpenNote names the fix task's open PR in a green lift's cause and in its done detail.
	CIFixPROpenNote = "; fix task %s keeps PR #%d open"
	// CIFixNudgeLostLog is logged when the fix task cannot be told that its red is gone.
	CIFixNudgeLostLog = "sched: cannot tell the fix task that the base is green"
)

// olderGreen reports a green read of a head other than h's red head whose checks all ended before h opened: an
// older head, never one newer than the red (SCENARIOS MG-35). A check without a time proves nothing.
func olderGreen(h model.Hold, head forge.BranchHead) bool {
	if h.BaseSHA == "" || head.SHA == h.BaseSHA || h.CreatedAt.IsZero() {
		return false
	}
	var last time.Time
	for _, c := range head.Checks {
		if c.State != forge.CheckPending && c.UpdatedAt.After(last) {
			last = c.UpdatedAt
		}
	}
	return !last.IsZero() && last.Before(h.CreatedAt)
}

// liftGreen lifts ci hold h on the green base head; a branches hold stays, and so does a green read of an older head
// (SCENARIOS MG-8, MG-35, FX-2).
func (s *Scheduler) liftGreen(ctx context.Context, p config.Project, h model.Hold, head forge.BranchHead) (bool, error) {
	if h.Scope == model.HoldScopeBranches {
		return false, nil
	}
	if olderGreen(h, head) {
		s.logFor(p.Name, h.FixTask, "").InfoContext(ctx, CIOlderGreenLog, "hold", h.ID, "sha", head.SHA,
			"red", h.BaseSHA)
		return false, nil
	}
	why, err := s.withFixPR(ctx, h, p.Base+CIGreenNote+head.SHA)
	if err != nil {
		return false, err
	}
	lifted, err := s.liftBecause(ctx, p, h, why)
	if err != nil || !lifted {
		return lifted, err
	}
	return true, s.tellFixGreen(ctx, p, h)
}

// liftIfGreen reads the base and lifts h on a green head; readErr is an unreadable base.
func (s *Scheduler) liftIfGreen(ctx context.Context, p config.Project, h model.Hold) (lifted bool, readErr, err error) {
	head, readErr := s.d.BaseCI.BaseChecks(ctx, p)
	if readErr != nil {
		return false, readErr, nil
	}
	if v, _ := baseVerdict(head.Checks); v != ciGreen {
		return false, nil, nil
	}
	lifted, err = s.liftGreen(ctx, p, h, head)
	return lifted, nil, err
}

// fixNothingRead reads the base off the loop for the fix task of h that reported nothing: a green base lifts h and
// ends the task done, an adopted task ends done and the hold gets its own fix task, else the owner is asked as before
// (SCENARIOS MG-8, MG-35).
func (s *Scheduler) fixNothingRead(ctx context.Context, p config.Project, run model.Run, h model.Hold,
	text string) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		lifted, readErr, err := s.liftIfGreen(ctx, p, h)
		replaced := renewNone
		if err == nil && !lifted {
			var unread error
			if replaced, unread, err = s.renewCIFix(ctx, p, h, true); unread != nil {
				log.WarnContext(ctx, CIUnreadLog, "hold", h.ID, "err", unread)
			}
		}
		s.post(ctx, func(ctx context.Context) {
			switch {
			case err != nil:
			case replaced != renewNone:
				err = s.adoptedNothingEnd(ctx, p, run, text)
			default:
				err = s.fixNothingEnd(ctx, p, run, text, readErr)
			}
			if err != nil {
				s.failWith(ctx, log, fmt.Errorf("sched: end the nothing of fix task %s: %w", run.TaskID, err))
			}
		})
	})
	return nil
}

// adoptedNothingEnd ends done the reported run of an adopted fix task the hold no longer waits for; a run something
// else moved on is left alone.
func (s *Scheduler) adoptedNothingEnd(ctx context.Context, p config.Project, run model.Run, text string) error {
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("read run %s: %w", run.ID, err)
	}
	if cur.State != model.RunReported {
		return nil
	}
	return s.closeAnalysis(ctx, p, cur, IdleDetail+text)
}

// fixNothingEnd ends the reported run of a fix task once the base was read: done when its hold is gone, else to the
// owner; a run something else moved on is left alone.
func (s *Scheduler) fixNothingEnd(ctx context.Context, p config.Project, run model.Run, text string,
	readErr error) error {
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("read run %s: %w", run.ID, err)
	}
	if cur.State != model.RunReported {
		return nil
	}
	_, standing, err := s.activeCIHold(ctx, p.Name, run.TaskID)
	if err != nil {
		return err
	}
	if !standing {
		detail, err := s.redGoneDetail(ctx, run.TaskID, text)
		if err != nil {
			return err
		}
		return s.closeAnalysis(ctx, p, cur, detail)
	}
	if readErr != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, CIUnreadLog, "err", readErr)
		return s.askOwnerErr(ctx, p, cur, model.StopOther, readErr, fmt.Sprintf("%s%s; CI of %s unreadable: %v", CIFixNothingDetail,
			text, p.Base, readErr))
	}
	return s.askOwner(ctx, p, cur, model.StopOther, CIFixNothingDetail+text)
}

// redGoneDetail is the done detail of fix task id that reported text, naming its open PR.
func (s *Scheduler) redGoneDetail(ctx context.Context, id model.TaskID, text string) (string, error) {
	fix, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return "", fmt.Errorf("read the fix task %s: %w", id, err)
	}
	pr, err := s.taskPR(ctx, fix)
	if err != nil {
		return "", err
	}
	detail := CIRedGoneDetail + text
	if pr > 0 {
		detail += fmt.Sprintf(CIFixPROpenNote, id, pr)
	}
	return detail, nil
}

// withFixPR appends the open PR of h's unfinished fix task to the lift cause why, so a lift never drops it silently.
func (s *Scheduler) withFixPR(ctx context.Context, h model.Hold, why string) (string, error) {
	fix, err := s.d.Store.Task(ctx, h.FixTask)
	if err != nil {
		return "", fmt.Errorf("read the fix task %s: %w", h.FixTask, err)
	}
	if fix.State.Terminal() {
		return why, nil
	}
	pr, err := s.taskPR(ctx, fix)
	if err != nil || pr == 0 {
		return why, err
	}
	return why + fmt.Sprintf(CIFixPROpenNote, h.FixTask, pr), nil
}

// tellFixGreen tells h's fix task, off the loop, that its red is gone: a live run gets `nudge-ci-green`, a task
// waiting on the owner after it reported nothing ends done (SCENARIOS MG-35).
func (s *Scheduler) tellFixGreen(ctx context.Context, p config.Project, h model.Hold) error {
	fix, err := s.d.Store.Task(ctx, h.FixTask)
	if err != nil {
		return fmt.Errorf("read the fix task %s: %w", h.FixTask, err)
	}
	runs, err := s.d.Store.Runs(ctx, h.FixTask)
	if err != nil {
		return fmt.Errorf("read the runs of %s: %w", h.FixTask, err)
	}
	if len(runs) == 0 {
		return nil
	}
	last := runs[len(runs)-1]
	switch {
	case fix.State == model.TaskRunning && (last.State == model.RunWorking || last.State == model.RunStalled):
		return s.nudgeFixGreen(ctx, p, last)
	case fix.State == model.TaskNeedsOwner && last.Result != nil && last.Result.Kind == model.ResultNothing:
		log := s.logFor(p.Name, h.FixTask, last.ID)
		s.post(ctx, func(ctx context.Context) {
			if err := s.endParkedFix(ctx, p, last); err != nil {
				s.failWith(ctx, log, fmt.Errorf("sched: end fix task %s after the green lift: %w", h.FixTask, err))
			}
		})
	}
	return nil
}

// nudgeFixGreen sends `nudge-ci-green` to the fix task's live run and records it; a failed nudge is logged.
func (s *Scheduler) nudgeFixGreen(ctx context.Context, p config.Project, run model.Run) error {
	text, err := prompt.Render(prompt.NudgeCIGreen, prompt.Vars{Repo: p.Path, Base: p.Base})
	if err != nil {
		return fmt.Errorf("render %s: %w", prompt.NudgeCIGreen, err)
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if err := promptSubmitted(ctx, s.d.Runtime, log, handle(p.Name, run), text); err != nil {
		log.WarnContext(ctx, CIFixNudgeLostLog, "agent", run.Worker.Agent, "err", err)
		return nil
	}
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: string(prompt.NudgeCIGreen),
			Attrs: model.Attrs{model.AttrKind: string(model.NudgeKindCIFixed)}})
		return err
	})
}

// endParkedFix ends done a fix task still waiting on the owner after it reported nothing, whose hold a green base
// lifted, and closes its questions.
func (s *Scheduler) endParkedFix(ctx context.Context, p config.Project, run model.Run) error {
	fix, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("read the fix task %s: %w", run.TaskID, err)
	}
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("read run %s: %w", run.ID, err)
	}
	if fix.State != model.TaskNeedsOwner || cur.Result == nil || cur.Result.Kind != model.ResultNothing {
		return nil
	}
	detail, err := s.redGoneDetail(ctx, run.TaskID, cur.Result.Text)
	if err != nil {
		return err
	}
	if cur.State.Terminal() {
		err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, run.TaskID, model.TaskDone, detail)
		})
	} else {
		err = s.closeAnalysis(ctx, p, cur, detail)
	}
	if err != nil {
		return err
	}
	if s.d.Owner != nil {
		fix.State = model.TaskDone
		s.closeStale(ctx, fix)
	}
	return nil
}
