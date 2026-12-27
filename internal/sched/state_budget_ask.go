package sched

import (
	"cmp"
	"context"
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
// budget_exceeded and notes it to the owner (SCENARIOS WD-28). A reported run whose
// agent still works is looked at again after another budget (SCENARIOS WD-37).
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
	if s.logs.holds(t.TaskID, v.since, now, leaseTerm(p, model.LeaseGate)) {
		s.budgets.held(t.TaskID, now)
		return s.rearm(ctx, t, now.Add(SlotRepoll), nil)
	}
	if v.hold != "" {
		s.d.Stats.BudgetHeld(v.hold)
		if v.hold != model.BudgetHeldDrain {
			s.budgets.held(t.TaskID, now)
		}
		return s.rearm(ctx, t, now.Add(SlotRepoll), nil)
	}
	if due := v.from.Add(limit); now.Before(due) {
		return s.rearm(ctx, t, due, nil)
	}
	if v.phase == model.PhaseReported {
		run, err := s.latestRun(ctx, t.TaskID)
		if err != nil {
			return err
		}
		if s.watchOf(run.ID).working() {
			return s.rearm(ctx, t, now.Add(limit), nil)
		}
	}
	return s.exceedBudget(ctx, p, t, v.phase, v.since, limit, v.end)
}

// unknownState names the state of an after task the store does not know.
const unknownState = "unknown"

// budgetAdvice is the recommended command per phase; none resumes without a changed input.
var budgetAdvice = map[model.BudgetPhase]string{
	model.PhaseReported: "read fanind's log for why the reported pull request of %s did not reach the checks " +
		"and fix that cause",
	model.PhaseGateRead: "check the pull request of %s on the forge and fanind's log for the read of its checks, " +
		"then fix the token or forge cause",
	model.PhaseReviewStart: "read fanind's log for why the review of %s did not start and fix the reviewer setup",
	model.PhaseCIPending: "open the checks of the pull request of %s on the forge; " +
		"re-run or fix the CI run that does not finish",
	model.PhaseCIBacklog:     "wait: the check runs of %s wait for a free runner; add runners or cancel other queued runs to speed it up",
	model.PhaseQueuedBlocked: "merge or cancel what %s waits on, or drop the wait with fanin task release",
	model.PhaseOwnerWait:     "answer the open question of %s, or cancel it with fanin task cancel",
}

// budgetWaitsFor is the one thing a task waits for per phase; a queued task with a stuck end names that instead.
var budgetWaitsFor = map[model.BudgetPhase]string{
	model.PhaseReported:      "the checks to take up its report",
	model.PhaseGateRead:      "a read of the checks of its pull request",
	model.PhaseReviewStart:   "a review of its pull request to start",
	model.PhaseCIPending:     "the checks of its pull request to finish",
	model.PhaseCIBacklog:     "a free CI runner",
	model.PhaseQueuedBlocked: "its next start, though nothing it waited on blocks it",
	model.PhaseOwnerWait:     "your answer",
}

// exceedBudget records budget_exceeded for the phase, disarms t and notes it to the owner; it asks nothing.
func (s *Scheduler) exceedBudget(ctx context.Context, p config.Project, t store.Timer, phase model.BudgetPhase,
	since time.Time, limit time.Duration, end waitEnd) error {
	age := s.d.Clock.Now().Sub(since).Round(time.Second)
	text := fmt.Sprintf("Task %s has been in %s for %s without progress (budget %s).", t.TaskID, phase, age, limit)
	waits := " It waits for " + budgetWaitsFor[phase] + "."
	switch {
	case phase == model.PhaseQueuedBlocked && end.ceiling:
		waits = " It waits for a free place among the open pull requests."
	case phase == model.PhaseQueuedBlocked && end.task != "":
		waits = fmt.Sprintf(" It waits on %s, which is %s.", end.task, cmp.Or(string(end.state), unknownState))
	}
	record := func(ctx context.Context, tx *store.Tx) error {
		if err := tx.DisarmTimer(ctx, t.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventBudgetExceeded, Project: p.Name, TaskID: t.TaskID,
			Detail: text + waits, Attrs: model.Attrs{model.AttrBudgetPhase: string(phase),
				model.AttrBudgetSeconds: strconv.FormatInt(int64(limit/time.Second), 10),
				model.AttrBudgetSince:   sinceAttr(since)}})
		return err
	}
	log := s.logFor(p.Name, t.TaskID, "")
	log.WarnContext(ctx, "sched: state budget exceeded", "phase", phase, "budget", limit, "age", age)
	s.d.Stats.BudgetExceeded(phase)
	if err := s.d.Store.Transition(ctx, record); err != nil {
		return fmt.Errorf("sched: record the exceeded state budget of %s: %w", t.TaskID, err)
	}
	s.note(ctx, log, model.Run{}, notify.Note{Project: p.Name, TaskID: t.TaskID,
		Text: text + waits + " Recommended: " + fmt.Sprintf(budgetAdvice[phase], t.TaskID) + "."})
	return nil
}
