package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The details of a blocker park the owner answered (SCENARIOS OC-50).
const (
	// BlockerRegateDetail is the task detail of a blocker-parked PR gated again on the owner's answer %q.
	BlockerRegateDetail = "the owner answered the blocker question (%s): the PR is gated again"
	// BlockerRequeueDetail is the task detail of a blocker-parked task queued again on the owner's answer %q, its
	// worker gone.
	BlockerRequeueDetail = "the owner answered the blocker question (%s) and the worker is gone: queued again"
)

// blockerAnswered ends the blocker park of the task of ev when the owner answered its blocker question: an accept
// marks the parked blockers accepted, so no review or arbiter takes them up again, and either answer gates the same
// PR again in one transaction, or queues the task when its worker is gone (SCENARIOS OC-50).
func (s *Scheduler) blockerAnswered(ctx context.Context, p config.Project, ev model.Event) error {
	q, ok, err := s.answeredOf(ctx, ev)
	if err != nil || !ok || q.Kind != model.QuestionBlocker || q.AnsweredBy != model.AnsweredByOwner {
		return err
	}
	return s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, ev.TaskID)
		if err != nil || task.State != model.TaskPaused {
			return err
		}
		last, err := tx.LatestRun(ctx, task.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		hasRun := err == nil
		reported := hasRun && last.State == model.RunReported && last.Result != nil &&
			last.Result.Kind == model.ResultDonePR
		settled := false
		if reported && q.Answer == model.BlockerAccept {
			arbiter, err := tx.AskedFromArbiter(ctx, q.ID)
			if err != nil {
				return err
			}
			if settled, err = acceptBlockers(ctx, tx, task, last.Result.PR, arbiter); err != nil {
				return err
			}
		}
		// A gone worker is queued again only when something else is open; an accept that settles the ledger gates
		// the kept run, so the same head goes on to merge-readiness (OC-69).
		if reported && (settled || (s.watched[last.ID] != nil && !s.paneGone(last.ID))) {
			detail := fmt.Sprintf(BlockerRegateDetail, q.Answer)
			if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, detail); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateRetried, Project: p.Name, TaskID: task.ID,
				RunID: last.ID, Detail: detail})
			return err
		}
		detail := fmt.Sprintf(BlockerRequeueDetail, q.Answer)
		resumed := model.Event{Type: model.EventTaskResumed, Project: p.Name, TaskID: task.ID, Detail: detail}
		if hasRun && !last.State.Terminal() {
			if err := endRun(ctx, tx, last.ID, detail); err != nil {
				return err
			}
			resumed.RunID = last.ID
		}
		if err := tx.SetTaskState(ctx, task.ID, model.TaskQueued, detail); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, resumed)
		return err
	})
}

// acceptBlockers marks the parked blockers of PR pr accepted: every open one after an arbiter's park, else the open
// owner-decision ones; the stall count starts over. It reports whether no blocker but a follow-up one stands after.
func acceptBlockers(ctx context.Context, tx *store.Tx, task model.Task, pr int, arbiter bool) (bool, error) {
	l, prog, err := tx.BlockerLedger(ctx, task.Project, pr)
	if err != nil {
		return false, err
	}
	settled := true
	for i, b := range l {
		if b.Open() && (arbiter || b.Class == model.BlockerOwnerDecision) {
			l[i].Status = model.BlockerAccepted
		}
		if l[i].Open() && l[i].Class != model.BlockerFollowUp {
			settled = false
		}
	}
	prog.Stalled = 0
	_, err = tx.SaveBlockers(ctx, task, pr, l, nil, prog)
	return settled, err
}

// answeredOf is the newest answered question of the run of ev; ok is false for none.
func (s *Scheduler) answeredOf(ctx context.Context, ev model.Event) (model.OwnerQuestion, bool, error) {
	if ev.RunID == "" {
		return model.OwnerQuestion{}, false, nil
	}
	qs, err := s.d.Store.TaskQuestions(ctx, ev.TaskID)
	if err != nil {
		return model.OwnerQuestion{}, false, fmt.Errorf("sched: read the questions of %s: %w", ev.TaskID, err)
	}
	for i := len(qs) - 1; i >= 0; i-- {
		if qs[i].Answer != "" && qs[i].RunID == ev.RunID {
			return qs[i], true, nil
		}
	}
	return model.OwnerQuestion{}, false, nil
}

// ownerAccepted reports whether the red review on head of PR pr is one fanin posted and the owner has since
// accepted: no blocker of the ledger stands and one is accepted (SCENARIOS OC-50).
func (s *Scheduler) ownerAccepted(ctx context.Context, p config.Project, id model.TaskID, pr int,
	head string) (bool, error) {
	if s.d.Reviewer == nil || head == "" || s.reviewed[id] != head {
		return false, nil
	}
	l, _, err := s.d.Store.BlockerLedger(ctx, p.Name, pr)
	if err != nil {
		return false, fmt.Errorf("sched: read the blocker ledger of %s#%d: %w", p.Name, pr, err)
	}
	accepted := false
	for _, b := range l {
		if b.Open() && b.Class != model.BlockerFollowUp {
			return false, nil
		}
		accepted = accepted || b.Status == model.BlockerAccepted
	}
	return accepted, nil
}

// acceptedReview passes the red review res of PR pr when the owner accepted its blockers on that head; done is false
// when res is any other red.
func (s *Scheduler) acceptedReview(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (done bool, err error) {
	if res.Cause != gate.CauseReview {
		return false, nil
	}
	ok, err := s.ownerAccepted(ctx, p, run.TaskID, pr, res.Head)
	switch {
	case err != nil:
		return true, s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+"#"+strconv.Itoa(pr)+": "+err.Error())
	case !ok:
		return false, nil
	}
	return true, s.acceptReview(ctx, p, run, pr, res.Head)
}

// acceptReview posts fanin/review success on head in the background and gates the PR again at once; a failed post
// goes to the owner as a gate error, never as a verdict.
func (s *Scheduler) acceptReview(ctx context.Context, p config.Project, run model.Run, pr int, head string) error {
	if s.accepting[run.TaskID] == head {
		return nil
	}
	s.accepting[run.TaskID] = head
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: the owner accepted the blockers; fanin/review passes without a review", "pr", pr,
		"head", head)
	lctx := ctx
	s.goCounted(ctx, log, func(ctx context.Context) {
		err := s.d.Reviewer.Accept(ctx, p, pr, head)
		s.post(lctx, func(ctx context.Context) {
			delete(s.accepting, run.TaskID)
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			if err != nil {
				err = s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+"#"+strconv.Itoa(pr)+": "+err.Error())
			} else {
				err = s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now())
			}
			if err != nil {
				s.keepGateWait(run.TaskID)
				s.fail(ctx, err)
			}
		})
	})
	return nil
}
