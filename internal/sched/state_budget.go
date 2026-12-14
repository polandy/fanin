package sched

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// TimerStateBudget bounds how long an open task sits in one budget phase without progress (SCENARIOS WD-28).
const TimerStateBudget = "state_budget"

// budgetEvents are the event types after which the budget of their task is armed again; reconciled is never one.
var budgetEvents = []model.EventType{model.EventTaskCreated, model.EventTaskState, model.EventResultReported,
	model.EventGateVerdict, model.EventGateRetried, model.EventReviewPosted, model.EventReviewResult,
	model.EventReviewFailed, model.EventReviewTimedOut, model.EventQueueWaiting, model.EventTaskReleased,
	model.EventTaskEdited, model.EventQuestionAnswered, model.EventOwnerGo, model.EventTaskResumed}

// ciWaitTimers are the gate timers of a wait on pending checks.
var ciWaitTimers = []string{gate.TimerWait, gate.TimerPoll, gate.TimerSettle}

// blockedWaits are the queue waits a queued task's budget bounds.
var blockedWaits = []model.WaitKind{model.WaitPredecessor, model.WaitActivePR, model.WaitParkedCeiling}

// drivingLeases are the background activities that move a gating task by themselves, each under its own term.
var drivingLeases = []model.LeaseKind{model.LeaseMerge, model.LeasePreGo, model.LeaseVerify, model.LeaseReview}

// budgetFacts is what the phase of a task's budget is decided on; each state reads only what it needs.
type budgetFacts struct {
	task model.Task
	// run is the state of the latest run; reportedAt the newest result_reported.
	run        model.RunState
	reportedAt time.Time
	// verdict is the newest gate verdict when hasVerdict; retriedAt the newest gate_retried; reviewFailAt the
	// newest review_failed or review_timed_out.
	verdict      model.GateVerdict
	hasVerdict   bool
	retriedAt    time.Time
	reviewFailAt time.Time
	// leased says a driving lease is held; ciWait that a gate timer waits on pending checks.
	leased bool
	ciWait bool
	// wait is the recorded queue wait; waitAt the newest queue_waiting, task_released or task_edited.
	wait   model.WaitKind
	waitAt time.Time
	// retryable is the attr of the newest task_state; answeredAt the newest question_answered.
	retryable  bool
	answeredAt time.Time
}

// phaseOf is the budget phase of the task in f and since when it ran without progress; "" has no budget.
func phaseOf(f budgetFacts) (model.BudgetPhase, time.Time) {
	since := f.task.StateSince
	if since.IsZero() {
		since = f.task.CreatedAt
	}
	switch f.task.State {
	case model.TaskRunning:
		if f.run == model.RunReported {
			return model.PhaseReported, later(since, f.reportedAt)
		}
	case model.TaskGating:
		since = later(since, f.retriedAt)
		current := f.hasVerdict && !f.verdict.At.Before(since)
		switch {
		case current && f.verdict.State == model.VerdictGreen && f.verdict.Ready, f.leased:
			// The go wait shows only its age; a lease has its own term.
		case current && noReview(f.verdict):
			return model.PhaseReviewStart, later(f.verdict.At, f.reviewFailAt)
		case f.ciWait && current:
			return model.PhaseCIPending, later(since, f.verdict.At)
		case f.ciWait:
			return model.PhaseCIPending, since
		case !current:
			return model.PhaseGateRead, since
		}
	case model.TaskQueued:
		if slices.Contains(blockedWaits, f.wait) {
			return model.PhaseQueuedBlocked, later(since, f.waitAt)
		}
	case model.TaskNeedsOwner, model.TaskPaused:
		if !f.retryable {
			return model.PhaseOwnerWait, later(since, f.answeredAt)
		}
	}
	return "", time.Time{}
}

// noReview reports whether v is red only for a head without any review.
func noReview(v model.GateVerdict) bool {
	return v.State == model.VerdictRed && v.Reason == model.ReasonReviewNotReady &&
		strings.Contains(v.Summary, gate.NoReviewPrefix)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// stateBudget is p's budget of phase; zero has none.
func stateBudget(p config.Project, phase model.BudgetPhase) time.Duration {
	b := p.Budgets.State
	switch phase {
	case model.PhaseReported:
		return b.Reported.Std()
	case model.PhaseGateRead:
		return b.GateRead.Std()
	case model.PhaseReviewStart:
		return b.ReviewStart.Std()
	case model.PhaseCIPending:
		return b.CIPending.Std()
	case model.PhaseQueuedBlocked:
		return b.QueuedBlocked.Std()
	case model.PhaseOwnerWait:
		return b.OwnerReminder.Std()
	}
	return 0
}

// budgetOnEvent arms the budget of the task of ev again when ev is a progress event of a scheduled project with
// budgets. A failed arm never fails the applied event: the task is owed and the next timer pass arms it.
func (s *Scheduler) budgetOnEvent(ctx context.Context, ev model.Event) error {
	p, ok := s.project(ev.Project)
	if !ok || ev.TaskID == "" || !hasBudgets(p) || !slices.Contains(budgetEvents, ev.Type) {
		return nil
	}
	if err := s.armStateBudget(ctx, p, ev.TaskID); err != nil {
		if ctx.Err() != nil {
			return err
		}
		s.logFor(p.Name, ev.TaskID, "").ErrorContext(ctx, budgetOwedLog, "err", err)
		s.budgetOwed[ev.TaskID] = true
	}
	return nil
}

// budgetOwedLog is logged when a task's state budget could not be armed; the next timer pass arms it.
const budgetOwedLog = "sched: cannot arm the state budget; the next timer pass arms it"

// payBudgets arms the owed state budgets; a task that fails again stays owed and fails the pass.
func (s *Scheduler) payBudgets(ctx context.Context) error {
	for id := range s.budgetOwed {
		task, err := s.d.Store.Task(ctx, id)
		if err != nil {
			return fmt.Errorf("sched: read task %s for its owed state budget: %w", id, err)
		}
		if p, ok := s.project(task.Project); ok {
			if err := s.armStateBudget(ctx, p, id); err != nil {
				return err
			}
		}
		delete(s.budgetOwed, id)
	}
	return nil
}

// hasBudgets reports whether p sets any state budget.
func hasBudgets(p config.Project) bool {
	return p.Budgets.State != config.StateBudgets{}
}

// armAllBudgets arms the budget of every open task of the scheduled projects at start; a timer already due at the
// same time is kept, so a restart keeps each deadline.
func (s *Scheduler) armAllBudgets(ctx context.Context) error {
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the open tasks for their state budgets: %w", err)
	}
	for _, t := range tasks {
		if p, ok := s.project(t.Project); ok && hasBudgets(p) {
			if err := s.armStateBudget(ctx, p, t.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// budgetMark is the phase and since of the newest budget_exceeded of a task; ok is false when it has none.
type budgetMark struct {
	phase model.BudgetPhase
	since string
	ok    bool
}

func (m budgetMark) is(phase model.BudgetPhase, since time.Time) bool {
	return m.ok && m.phase == phase && m.since == sinceAttr(since)
}

func sinceAttr(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// armStateBudget arms the task's budget at the end of its current phase, disarms it when the phase has none or ran
// over already, and closes a budget question the task has moved past (SCENARIOS WD-28).
func (s *Scheduler) armStateBudget(ctx context.Context, p config.Project, id model.TaskID) error {
	phase, since, mark, armed, err := s.budgetState(ctx, id)
	if err != nil {
		return err
	}
	if mark.ok && !mark.is(phase, since) {
		if err := s.closeBudget(ctx, id); err != nil {
			return err
		}
	}
	limit := stateBudget(p, phase)
	var due time.Time
	if limit > 0 && !mark.is(phase, since) {
		due = since.Add(limit)
	}
	if armed == nil && due.IsZero() || armed != nil && armed.DueAt.Equal(due) {
		return nil
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if armed != nil {
			if err := tx.DisarmTimer(ctx, armed.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		if due.IsZero() {
			return nil
		}
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: id, Kind: TimerStateBudget, DueAt: due})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: arm the state budget of %s: %w", id, err)
	}
	return nil
}

// budgetState reads the phase of task id, the newest budget_exceeded and the armed budget timer, nil if none.
func (s *Scheduler) budgetState(ctx context.Context, id model.TaskID) (model.BudgetPhase, time.Time, budgetMark,
	*store.Timer, error) {
	var mark budgetMark
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return "", time.Time{}, mark, nil, fmt.Errorf("sched: read task %s for its state budget: %w", id, err)
	}
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return "", time.Time{}, mark, nil, fmt.Errorf("sched: read the armed timers: %w", err)
	}
	var armed *store.Timer
	ciWait := false
	for _, t := range timers {
		switch {
		case t.TaskID != id:
		case t.Kind == TimerStateBudget:
			armed = &t
		case slices.Contains(ciWaitTimers, t.Kind):
			ciWait = true
		}
	}
	ev, ok, err := s.lastTaskEvent(ctx, id, model.EventBudgetExceeded)
	if err != nil {
		return "", time.Time{}, mark, nil, err
	}
	if ok {
		mark = budgetMark{phase: model.BudgetPhase(ev.Attrs[model.AttrBudgetPhase]),
			since: ev.Attrs[model.AttrBudgetSince], ok: true}
	}
	if task.State.Terminal() {
		return "", time.Time{}, mark, armed, nil
	}
	f, err := s.budgetFacts(ctx, task)
	if err != nil {
		return "", time.Time{}, mark, nil, err
	}
	f.ciWait = ciWait
	phase, since := phaseOf(f)
	return phase, since, mark, armed, nil
}

// budgetFacts reads the facts phaseOf needs for task's state.
func (s *Scheduler) budgetFacts(ctx context.Context, task model.Task) (budgetFacts, error) {
	f := budgetFacts{task: task}
	at := func(typ model.EventType) (time.Time, error) {
		ev, ok, err := s.lastTaskEvent(ctx, task.ID, typ)
		if err != nil || !ok {
			return time.Time{}, err
		}
		return ev.At, nil
	}
	newest := func(types ...model.EventType) (time.Time, error) {
		var out time.Time
		for _, typ := range types {
			t, err := at(typ)
			if err != nil {
				return time.Time{}, err
			}
			out = later(out, t)
		}
		return out, nil
	}
	var err error
	switch task.State {
	case model.TaskRunning:
		runs, rerr := s.d.Store.Runs(ctx, task.ID)
		if rerr != nil {
			return f, fmt.Errorf("sched: read the runs of %s: %w", task.ID, rerr)
		}
		if len(runs) > 0 {
			f.run = runs[len(runs)-1].State
		}
		f.reportedAt, err = at(model.EventResultReported)
	case model.TaskGating:
		f.verdict, f.hasVerdict, err = s.latestVerdict(ctx, task.ID)
		if errors.Is(err, model.ErrMalformedVerdict) {
			f.hasVerdict, err = false, nil // watchGated reads the gate again (GH-51)
		}
		if err != nil {
			return f, err
		}
		for _, k := range drivingLeases {
			held, err := s.hasLease(ctx, task.ID, k)
			if err != nil {
				return f, err
			}
			f.leased = f.leased || held
		}
		if f.retriedAt, err = at(model.EventGateRetried); err != nil {
			return f, err
		}
		f.reviewFailAt, err = newest(model.EventReviewFailed, model.EventReviewTimedOut)
	case model.TaskQueued:
		kinds, rerr := s.d.Store.QueueWaits(ctx, task.Project)
		if rerr != nil {
			return f, fmt.Errorf("sched: %w", rerr)
		}
		f.wait = kinds[task.ID]
		f.waitAt, err = newest(model.EventQueueWaiting, model.EventTaskReleased, model.EventTaskEdited)
	case model.TaskNeedsOwner, model.TaskPaused:
		ev, ok, rerr := s.lastTaskEvent(ctx, task.ID, model.EventTaskState)
		if rerr != nil {
			return f, rerr
		}
		f.retryable = ok && ev.Attrs[model.AttrRetryable] == model.AttrTrue
		f.answeredAt, err = at(model.EventQuestionAnswered)
	}
	return f, err
}

// lastTaskEvent is the newest event of typ of task id; ok is false when it has none.
func (s *Scheduler) lastTaskEvent(ctx context.Context, id model.TaskID, typ model.EventType) (model.Event, bool, error) {
	ev, err := s.d.Store.LastTaskEvent(ctx, id, typ)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return model.Event{}, false, nil
	case err != nil:
		return model.Event{}, false, fmt.Errorf("sched: read the newest %s of %s: %w", typ, id, err)
	}
	return ev, true, nil
}

// fireStateBudget decides the task's phase again: not due yet arms it at the new end, past its budget records one
// budget_exceeded and asks the owner once, or reminds them of an owner wait (SCENARIOS WD-28).
func (s *Scheduler) fireStateBudget(ctx context.Context, p config.Project, t store.Timer) error {
	phase, since, mark, _, err := s.budgetState(ctx, t.TaskID)
	if err != nil {
		return err
	}
	limit := stateBudget(p, phase)
	if limit == 0 || mark.is(phase, since) {
		return s.rearm(ctx, t, time.Time{}, nil)
	}
	now := s.d.Clock.Now()
	if due := since.Add(limit); now.Before(due) {
		return s.rearm(ctx, t, due, nil)
	}
	return s.exceedBudget(ctx, p, t, phase, since, limit)
}

// The texts of a budget question and reminder.
const (
	budgetAck     = "Acknowledged"
	budgetAckHint = "no change; fanind asks again only after the task makes progress and stalls anew"
	budgetDoLabel = "Act"
)

// budgetAdvice is the recommended command per phase; none resumes without a changed input.
var budgetAdvice = map[model.BudgetPhase]string{
	model.PhaseReported:      "read fanind's log for why the reported PR of %s did not reach the gate and fix that cause",
	model.PhaseGateRead:      "check the PR of %s on the forge and fanind's log for its gate read, then fix the token or forge cause",
	model.PhaseReviewStart:   "read fanind's log for why the review of %s did not start and fix the reviewer setup",
	model.PhaseCIPending:     "open the checks of the PR of %s on the forge; re-run or fix the CI run that does not finish",
	model.PhaseQueuedBlocked: "merge or cancel what %s waits on, or drop the wait with fanin task release",
	model.PhaseOwnerWait:     "answer the open question of %s, or cancel it with fanin task cancel",
}

// exceedBudget records budget_exceeded for the phase, disarms t and asks the owner once; an owner wait or a daemon
// without an owner channel gets a note instead.
func (s *Scheduler) exceedBudget(ctx context.Context, p config.Project, t store.Timer, phase model.BudgetPhase,
	since time.Time, limit time.Duration) error {
	age := s.d.Clock.Now().Sub(since).Round(time.Second)
	text := fmt.Sprintf("Task %s has been in %s for %s without progress (budget %s).", t.TaskID, phase, age, limit)
	advice := fmt.Sprintf(budgetAdvice[phase], t.TaskID)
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
		Question:    text + " Recommended: " + advice + ".",
		Options:     []model.Option{{Label: budgetDoLabel, Description: advice}, {Label: budgetAck, Description: budgetAckHint}},
		Recommended: recommendAct}
	if _, err := s.d.Owner.AskNoteWith(ctx, q, record); err != nil {
		return fmt.Errorf("sched: ask the owner about the exceeded state budget of %s: %w", t.TaskID, err)
	}
	return nil
}

// closeBudget closes the budget questions of a task that made progress.
func (s *Scheduler) closeBudget(ctx context.Context, id model.TaskID) error {
	if s.d.Owner == nil {
		return nil
	}
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the open questions for the budget of %s: %w", id, err)
	}
	if !slices.ContainsFunc(qs, func(q model.OwnerQuestion) bool { return q.TaskID == id && q.Kind == model.QuestionBudget }) {
		return nil
	}
	if err := s.d.Owner.CloseBudget(ctx, id); err != nil {
		return fmt.Errorf("sched: close the budget question of %s: %w", id, err)
	}
	return nil
}
