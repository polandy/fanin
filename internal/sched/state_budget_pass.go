package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// budgetPass is the loop's own state of the state budgets (SCENARIOS WD-28).
type budgetPass struct {
	// started is set once a timer pass armed every open task's budget; an event whose waiters are unreadable clears it.
	started bool
	// owed are the tasks whose budget could not be armed; the next timer pass arms them.
	owed map[model.TaskID]bool
	// heldAt is when a verify, a slot hold or a failed-log read last kept a task's budget still; the budget counts anew from it.
	heldAt map[model.TaskID]time.Time
}

// held notes that task id's budget was kept still at now.
func (b *budgetPass) held(id model.TaskID, now time.Time) {
	if b.heldAt == nil {
		b.heldAt = map[model.TaskID]time.Time{}
	}
	b.heldAt[id] = now
}

// onStoreEvent applies one store event of a scheduled project, then arms its task's state budget again.
func (s *Scheduler) onStoreEvent(ctx context.Context, ev model.Event) error {
	if err := s.applyStoreEvent(ctx, ev); err != nil {
		return err
	}
	return s.budgetOnEvent(ctx, ev)
}

// budgetOnEvent arms the budget of the task of ev and of its waiters again when ev is a progress event of a
// scheduled project. A failed arm never fails the applied event: the task is owed and the next timer pass arms it.
func (s *Scheduler) budgetOnEvent(ctx context.Context, ev model.Event) error {
	p, ok := s.project(ev.Project)
	if !ok || !slices.Contains(budgetEvents, ev.Type) || !slices.ContainsFunc(s.projects, hasBudgets) {
		return nil
	}
	var waiters []model.Task
	if slices.Contains(waiterEvents, ev.Type) {
		var err error
		if waiters, err = s.queuedAfter(ctx, ev.Project, ev.TaskID); err != nil {
			s.budgets.started = false // unknown waiters: the next timer pass arms every open task
			if ev.TaskID != "" {
				return s.oweBudget(ctx, p, ev.TaskID, err)
			}
			s.logFor(p.Name, "", "").ErrorContext(ctx, budgetOwedLog, "err", err)
			return ctx.Err()
		}
	}
	if ev.TaskID != "" {
		waiters = append([]model.Task{{ID: ev.TaskID, Project: ev.Project}}, waiters...)
	}
	for _, t := range waiters {
		wp, ok := s.project(t.Project)
		if !ok || !hasBudgets(wp) {
			continue
		}
		if err := s.armStateBudget(ctx, wp, t.ID); err != nil {
			if err := s.oweBudget(ctx, wp, t.ID, err); err != nil {
				return err
			}
		}
	}
	return nil
}

// budgetOnReading arms the budget of task id again after its stored gate reading changed: a check that started,
// ended or restarted moves the CI phases without an event (SCENARIOS WD-33).
func (s *Scheduler) budgetOnReading(ctx context.Context, project string, id model.TaskID) error {
	p, ok := s.project(project)
	if !ok || !hasBudgets(p) {
		return nil
	}
	if err := s.armStateBudget(ctx, p, id); err != nil {
		return s.oweBudget(ctx, p, id, err)
	}
	return nil
}

// oweBudget logs a failed arm of id's budget and owes it to the next timer pass; a canceled ctx is the error.
func (s *Scheduler) oweBudget(ctx context.Context, p config.Project, id model.TaskID, err error) error {
	if ctx.Err() != nil {
		return err
	}
	s.logFor(p.Name, id, "").ErrorContext(ctx, budgetOwedLog, "err", err)
	s.owe(id)
	return nil
}

// owe marks id's budget to be armed by the next timer pass.
func (s *Scheduler) owe(id model.TaskID) {
	if s.budgets.owed == nil {
		s.budgets.owed = map[model.TaskID]bool{}
	}
	s.budgets.owed[id] = true
}

// budgetOwedLog is logged when a task's state budget could not be armed; the next timer pass arms it.
const budgetOwedLog = "sched: cannot arm the state budget; the next timer pass arms it"

// payBudgets arms every open task's budget until one pass did, then the owed ones; a task that fails again stays
// owed and fails the pass. A broken chain fails it only after every other task is armed.
func (s *Scheduler) payBudgets(ctx context.Context) error {
	var broken []error
	if !s.budgets.started {
		if err := s.armAllBudgets(ctx); err != nil {
			if !brokenChain(err) {
				return err
			}
			broken = append(broken, err)
		}
		s.budgets.started = true
	}
	for id := range s.budgets.owed {
		task, err := s.d.Store.Task(ctx, id)
		if err != nil {
			return fmt.Errorf("sched: read task %s for its owed state budget: %w", id, err)
		}
		if p, ok := s.project(task.Project); ok {
			if err := s.armStateBudget(ctx, p, id); err != nil {
				if !brokenChain(err) {
					return err
				}
				broken = append(broken, err)
				continue
			}
		}
		delete(s.budgets.owed, id)
	}
	return errors.Join(broken...)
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
	var broken []error
	for _, t := range tasks {
		if p, ok := s.project(t.Project); ok && hasBudgets(p) {
			if err := s.armStateBudget(ctx, p, t.ID); err != nil {
				if !brokenChain(err) {
					return err
				}
				s.owe(t.ID)
				broken = append(broken, err)
			}
		}
	}
	return errors.Join(broken...)
}

// armStateBudget arms the task's budget at the end of its current phase, disarms it when the phase has none or ran
// over already, and closes a budget question the task has moved past (SCENARIOS WD-28).
func (s *Scheduler) armStateBudget(ctx context.Context, p config.Project, id model.TaskID) error {
	v, err := s.budgetState(ctx, id)
	if err != nil {
		return err
	}
	mark, armed := v.mark, v.armed
	if mark.ok && !mark.current {
		if err := s.closeBudget(ctx, id); err != nil {
			return err
		}
	}
	limit := stateBudget(p, v.phase)
	var due time.Time
	if limit > 0 && !mark.current {
		due = v.from.Add(limit)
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
