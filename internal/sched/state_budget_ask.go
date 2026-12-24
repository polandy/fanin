package sched

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// fireStateBudget decides the task's phase again: not due yet arms it at the new end, past its budget records one
// budget_exceeded and asks the owner once, or reminds them of an owner wait (SCENARIOS WD-28).
func (s *Scheduler) fireStateBudget(ctx context.Context, p config.Project, t store.Timer) error {
	v, err := s.budgetState(ctx, t.TaskID)
	if err != nil {
		return err
	}
	limit := stateBudget(p, v.phase)
	if limit == 0 || v.mark.current {
		return s.rearm(ctx, t, time.Time{}, nil)
	}
	now := s.d.Clock.Now()
	if v.hold != "" {
		s.d.Stats.BudgetHeld(v.hold)
		if v.hold != model.BudgetHeldDrain {
			if s.budgets.heldAt == nil {
				s.budgets.heldAt = map[model.TaskID]time.Time{}
			}
			s.budgets.heldAt[t.TaskID] = now
		}
		return s.rearm(ctx, t, now.Add(SlotRepoll), nil)
	}
	if due := v.from.Add(limit); now.Before(due) {
		return s.rearm(ctx, t, due, nil)
	}
	return s.exceedBudget(ctx, p, t, v.phase, v.since, limit)
}

// The texts of a budget question and reminder.
const (
	budgetAck      = "Acknowledged"
	budgetAckHint  = "no change; fanind asks again only after the task makes progress and stalls anew"
	budgetDoLabel  = "Act"
	budgetWait     = "Wait"
	budgetWaitHint = "the checks are queued behind other jobs, not stuck; fanind keeps waiting and asks nothing more"
)

// budgetAdvice is the recommended command per phase; none resumes without a changed input.
var budgetAdvice = map[model.BudgetPhase]string{
	model.PhaseReported:      "read fanind's log for why the reported PR of %s did not reach the gate and fix that cause",
	model.PhaseGateRead:      "check the PR of %s on the forge and fanind's log for its gate read, then fix the token or forge cause",
	model.PhaseReviewStart:   "read fanind's log for why the review of %s did not start and fix the reviewer setup",
	model.PhaseCIPending:     "open the checks of the PR of %s on the forge; re-run or fix the CI run that does not finish",
	model.PhaseCIBacklog:     "wait: the check runs of %s wait for a free runner; add runners or cancel other queued runs to speed it up",
	model.PhaseQueuedBlocked: "merge or cancel what %s waits on, or drop the wait with fanin task release",
	model.PhaseOwnerWait:     "answer the open question of %s, or cancel it with fanin task cancel",
}

// budgetEndAdvice is the recommended command of a queued_blocked wait whose stuck end is known.
const budgetEndAdvice = "move %s on: answer, merge, cancel or replace it; or drop the wait of %s with fanin task release"

// blockedOn is the stuck end of the chain queued task id waits in.
func (s *Scheduler) blockedOn(ctx context.Context, p config.Project, id model.TaskID) (waitEnd, error) {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return waitEnd{}, fmt.Errorf("sched: read task %s for its budget question: %w", id, err)
	}
	kinds, err := s.d.Store.QueueWaits(ctx, p.Name)
	if err != nil {
		return waitEnd{}, fmt.Errorf("sched: %w", err)
	}
	return s.waitEndOf(ctx, p, task, kinds[id])
}

// exceedBudget records budget_exceeded for the phase, disarms t and asks the owner once; an owner wait or a daemon
// without an owner channel gets a note instead.
func (s *Scheduler) exceedBudget(ctx context.Context, p config.Project, t store.Timer, phase model.BudgetPhase,
	since time.Time, limit time.Duration) error {
	age := s.d.Clock.Now().Sub(since).Round(time.Second)
	text := fmt.Sprintf("Task %s has been in %s for %s without progress (budget %s).", t.TaskID, phase, age, limit)
	advice := fmt.Sprintf(budgetAdvice[phase], t.TaskID)
	if phase == model.PhaseQueuedBlocked {
		end, err := s.blockedOn(ctx, p, t.TaskID)
		if err != nil {
			return err
		}
		if end.id != "" {
			text += fmt.Sprintf(" It waits on %s.", end)
			advice = fmt.Sprintf(budgetEndAdvice, end.id, t.TaskID)
		}
	}
	record := func(ctx context.Context, tx *store.Tx) error {
		if err := tx.DisarmTimer(ctx, t.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventBudgetExceeded, Project: p.Name, TaskID: t.TaskID,
			Detail: text, Attrs: model.Attrs{model.AttrBudgetPhase: string(phase),
				model.AttrBudgetSeconds: strconv.FormatInt(int64(limit/time.Second), 10),
				model.AttrBudgetSince:   sinceAttr(since)}})
		return err
	}
	log := s.logFor(p.Name, t.TaskID, "")
	log.WarnContext(ctx, "sched: state budget exceeded", "phase", phase, "budget", limit, "age", age)
	s.d.Stats.BudgetExceeded(phase)
	if phase == model.PhaseOwnerWait || s.d.Owner == nil {
		if err := s.d.Store.Transition(ctx, record); err != nil {
			return fmt.Errorf("sched: record the exceeded state budget of %s: %w", t.TaskID, err)
		}
		s.note(ctx, log, model.Run{}, notify.Note{Project: p.Name, TaskID: t.TaskID,
			Text: "Reminder: " + text + " Recommended: " + advice + "."})
		return nil
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: t.TaskID, Project: p.Name, Kind: model.QuestionBudget,
		Cause: model.StopOther, Question: text + " Recommended: " + advice + ".",
		Options:     []model.Option{{Label: budgetDoLabel, Description: advice}, {Label: budgetAck, Description: budgetAckHint}},
		Recommended: recommendAct}
	if phase == model.PhaseCIBacklog {
		q.Options = []model.Option{{Label: budgetWait, Description: budgetWaitHint},
			{Label: budgetDoLabel, Description: "add runners for the project or cancel other queued runs"}}
	}
	if _, err := s.d.Owner.AskNoteWith(ctx, q, record); err != nil {
		return fmt.Errorf("sched: ask the owner about the exceeded state budget of %s: %w", t.TaskID, err)
	}
	return nil
}
