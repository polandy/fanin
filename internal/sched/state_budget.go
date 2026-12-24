package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TimerStateBudget bounds how long an open task sits in one budget phase without progress (SCENARIOS WD-28).
const TimerStateBudget = "state_budget"

// budgetEvents are the event types after which the budget of their task is armed again; reconciled is never one.
var budgetEvents = []model.EventType{model.EventTaskCreated, model.EventTaskState, model.EventResultReported,
	model.EventGateVerdict, model.EventGateRetried, model.EventReviewPosted, model.EventReviewResult,
	model.EventReviewFailed, model.EventReviewTimedOut, model.EventQueueWaiting, model.EventTaskReleased,
	model.EventTaskEdited, model.EventQuestionAnswered, model.EventOwnerGo, model.EventTaskResumed, model.EventRunState}

// ciWaitTimers are the gate timers of a wait on pending checks.
var ciWaitTimers = []string{gate.TimerWait, gate.TimerPoll, gate.TimerSettle}

// blockedWaits are the queue waits a queued task's budget bounds.
var blockedWaits = []model.WaitKind{model.WaitPredecessor, model.WaitActivePR, model.WaitParkedCeiling}

// drivingLeases are the background activities that move a gating task by themselves, each under its own term.
var drivingLeases = []model.LeaseKind{model.LeaseMerge, model.LeasePreGo, model.LeaseVerify, model.LeaseReview}

// budgetFacts is what the phase of a task's budget is decided on; each state reads only what it needs.
type budgetFacts struct {
	task model.Task
	// run is the state of the latest run; reportedAt the later of the newest result_reported and the newest run_state
	// into reported, so work after a refused stop is not time in reported.
	run        model.RunState
	runID      model.RunID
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
	// reading is the readable stored gate reading of this gating stay when read; readAt is when it last changed.
	reading model.GateReading
	read    bool
	readAt  time.Time
	// wait is the recorded queue wait; waitAt the newest queue_waiting, task_released or task_edited; movedAt the
	// newest task_released or task_edited; livePred says the first open after task is open and drives itself,
	// predAt is since when that after task is in its state.
	wait     model.WaitKind
	waitAt   time.Time
	movedAt  time.Time
	livePred bool
	predAt   time.Time
	// retryable says the newest task_state recorded a transient cause; answeredAt the newest question_answered.
	retryable  bool
	answeredAt time.Time
}

// phaseOf is the budget phase of the task in f and since when it ran without progress; "" has no budget.
func phaseOf(f budgetFacts) (model.BudgetPhase, time.Time) {
	since := stateSince(f.task)
	switch f.task.State {
	case model.TaskRunning:
		if f.run == model.RunReported {
			return model.PhaseReported, later(since, f.reportedAt)
		}
	case model.TaskGating:
		return gatingBudgetPhase(f, later(since, f.retriedAt))
	case model.TaskQueued:
		if slices.Contains(blockedWaits, f.wait) && (f.wait != model.WaitPredecessor || !f.livePred) {
			return model.PhaseQueuedBlocked, later(later(since, f.waitAt), f.predAt)
		}
	case model.TaskNeedsOwner, model.TaskPaused:
		if !f.retryable {
			return model.PhaseOwnerWait, later(since, f.answeredAt)
		}
	}
	return "", time.Time{}
}

// gatingBudgetPhase is the budget phase of the gating task in f whose stay ran since since.
func gatingBudgetPhase(f budgetFacts, since time.Time) (model.BudgetPhase, time.Time) {
	current := f.hasVerdict && !f.verdict.At.Before(since)
	ciRuns := f.read && f.reading.CI == model.GateCIRunning
	if f.read {
		since = later(since, f.readAt) // a changed reading is progress: a check started, ended or restarted
	}
	switch {
	case current && f.verdict.State == model.VerdictGreen && f.verdict.Ready, f.leased:
		// The go wait shows only its age; a lease has its own term.
	case current && noReview(f.verdict):
		return model.PhaseReviewStart, later(f.verdict.At, f.reviewFailAt)
	case ciRuns && f.reading.Backlog():
		return model.PhaseCIBacklog, later(stateSince(f.task), f.reading.QueuedSince)
	case (f.ciWait || ciRuns) && current:
		return model.PhaseCIPending, later(since, f.verdict.At)
	case f.ciWait || ciRuns:
		return model.PhaseCIPending, since
	case !current:
		return model.PhaseGateRead, since
	}
	return "", time.Time{}
}

// noReview reports whether v is red only for a head without any review.
func noReview(v model.GateVerdict) bool {
	return v.State == model.VerdictRed && v.Reason == model.ReasonReviewNotReady &&
		strings.Contains(v.Summary, gate.NoReviewPrefix)
}

// stateSince is when t entered its state, its creation when unset.
func stateSince(t model.Task) time.Time {
	if t.StateSince.IsZero() {
		return t.CreatedAt
	}
	return t.StateSince
}

// livePredStates are the states of an after task that carries its own budget or owner question, so a task behind
// it waits as planned; backlog, failed and the terminal states drive nothing.
var livePredStates = []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskGating, model.TaskPostMerge,
	model.TaskNeedsOwner, model.TaskPaused}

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
	case model.PhaseCIBacklog:
		return b.CIBacklog.Std()
	case model.PhaseQueuedBlocked:
		return b.QueuedBlocked.Std()
	case model.PhaseOwnerWait:
		return b.OwnerReminder.Std()
	}
	return 0
}

// budgetMark is the phase and since of the newest budget_exceeded of a task; ok is false when it has none. current
// says it covers the task's current phase stretch, so it is neither asked again nor closed.
type budgetMark struct {
	phase   model.BudgetPhase
	since   string
	ok      bool
	current bool
}

// covers reports whether m covers phase since since; a queued_blocked mark covers the whole queued stay since
// moved, so a new wait kind does not ask again.
func (m budgetMark) covers(phase model.BudgetPhase, since, moved time.Time) bool {
	if !m.ok || m.phase != phase {
		return false
	}
	if m.since == sinceAttr(since) {
		return true
	}
	at, err := time.Parse(time.RFC3339Nano, m.since)
	return phase == model.PhaseQueuedBlocked && err == nil && !at.Before(moved)
}

func sinceAttr(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// budgetView is a task's budget now: its phase since its newest progress, where the budget counts from, why it does
// not count, the newest budget_exceeded and the armed budget timer, nil if none.
type budgetView struct {
	phase model.BudgetPhase
	since time.Time
	from  time.Time
	hold  model.BudgetHold
	mark  budgetMark
	armed *store.Timer
}

// budgetState reads the budget view of task id.
func (s *Scheduler) budgetState(ctx context.Context, id model.TaskID) (budgetView, error) {
	var mark budgetMark
	var none budgetView
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return none, fmt.Errorf("sched: read task %s for its state budget: %w", id, err)
	}
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return none, fmt.Errorf("sched: read the armed timers: %w", err)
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
		return none, err
	}
	if ok {
		mark = budgetMark{phase: model.BudgetPhase(ev.Attrs[model.AttrBudgetPhase]),
			since: ev.Attrs[model.AttrBudgetSince], ok: true}
	}
	if task.State.Terminal() {
		return budgetView{mark: mark, armed: armed}, nil
	}
	f, err := s.budgetFacts(ctx, task)
	if err != nil {
		return none, err
	}
	// The gate turn disarms its timer while it reads again; the kept pending state is the wait then.
	f.ciWait = ciWait || s.gates[id].Waiting()
	phase, since := phaseOf(f)
	mark.current = mark.covers(phase, since, later(stateSince(task), f.movedAt))
	v := budgetView{phase: phase, since: since, from: since, mark: mark, armed: armed}
	if phase == "" {
		delete(s.budgets.heldAt, id)
	} else if p, ok := s.project(task.Project); ok {
		hold, overdue := s.budgetHold(p, f, phase, since)
		if overdue {
			delete(s.budgets.heldAt, id)
		}
		v.hold, v.from = hold, s.countsFrom(f, phase, since)
	}
	return v, nil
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
			f.run, f.runID = runs[len(runs)-1].State, runs[len(runs)-1].ID
		}
		if f.reportedAt, err = at(model.EventResultReported); err != nil {
			return f, err
		}
		var moves []model.Event
		if moves, err = s.d.Store.TaskEventsOfType(ctx, task.ID, model.EventRunState); err != nil {
			return f, fmt.Errorf("sched: read the run states of %s: %w", task.ID, err)
		}
		for _, ev := range moves {
			if ev.Attrs[model.AttrRunState] == string(model.RunReported) {
				f.reportedAt = later(f.reportedAt, ev.At)
			}
		}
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
		if f.reviewFailAt, err = newest(model.EventReviewFailed, model.EventReviewTimedOut); err != nil {
			return f, err
		}
		rec, ok, rerr := s.d.Store.GateRecord(ctx, task.ID)
		if rerr != nil {
			return f, fmt.Errorf("sched: %w", rerr)
		}
		// A reading from before this gating stay says nothing about its head.
		if ok && !rec.Reading.Unreadable && !rec.ReadAt.Before(stateSince(task)) {
			f.reading, f.read, f.readAt = rec.Reading, true, rec.ReadAt
		}
	case model.TaskQueued:
		kinds, rerr := s.d.Store.QueueWaits(ctx, task.Project)
		if rerr != nil {
			return f, fmt.Errorf("sched: %w", rerr)
		}
		f.wait = kinds[task.ID]
		if f.wait == model.WaitPredecessor {
			if f.livePred, f.predAt, err = s.livePredecessor(ctx, task); err != nil {
				return f, err
			}
		}
		if f.movedAt, err = newest(model.EventTaskReleased, model.EventTaskEdited); err != nil {
			return f, err
		}
		f.waitAt, err = newest(model.EventQueueWaiting, model.EventTaskReleased, model.EventTaskEdited)
	case model.TaskNeedsOwner, model.TaskPaused:
		ev, ok, rerr := s.lastTaskEvent(ctx, task.ID, model.EventTaskState)
		if rerr != nil {
			return f, rerr
		}
		f.retryable = ok && model.TransientStop(ev.Attrs)
		f.answeredAt, err = at(model.EventQuestionAnswered)
	}
	return f, err
}

// livePredecessor reports whether the first after task of t that is not done is in a live state, and since when it
// is in its state; an unknown one is not live.
func (s *Scheduler) livePredecessor(ctx context.Context, t model.Task) (bool, time.Time, error) {
	for _, id := range t.After {
		pred, err := s.d.Store.Task(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return false, time.Time{}, nil
		case err != nil:
			return false, time.Time{}, fmt.Errorf("sched: read after task %s of %s for its state budget: %w", id, t.ID, err)
		case pred.State != model.TaskDone:
			return slices.Contains(livePredStates, pred.State), stateSince(pred), nil
		}
	}
	return false, time.Time{}, nil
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
