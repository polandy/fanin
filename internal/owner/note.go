package owner

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// MovedOnAnswer closes a stalled-loop question once its project runs again.
const MovedOnAnswer = "the project moved on"

// AskNote stores q and notifies the owner without moving its task: the task keeps its state, so a queued task
// stays ready (see SCENARIOS WD-13).
func (s *Service) AskNote(ctx context.Context, q model.OwnerQuestion) (string, error) {
	return s.AskNoteWith(ctx, q, nil)
}

// AskNoteWith is AskNote that first runs before, if set, in the same transaction (see SCENARIOS WD-28).
func (s *Service) AskNoteWith(ctx context.Context, q model.OwnerQuestion,
	before func(ctx context.Context, tx *store.Tx) error) (string, error) {
	var id string
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if before != nil {
			if err := before(ctx, tx); err != nil {
				return err
			}
		}
		var err error
		id, err = tx.AskQuestion(ctx, q)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("owner: ask about task %q: %w", q.TaskID, err)
	}
	s.notifyQuestion(ctx, q.Project, id, q)
	return id, nil
}

// CloseNote closes the open stalled-loop questions of a task whose project runs again.
func (s *Service) CloseNote(ctx context.Context, id model.TaskID) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.CloseTaskQuestions(ctx, id, model.QuestionStalled, MovedOnAnswer)
	})
	if err != nil {
		return fmt.Errorf("owner: close the stalled-loop questions of task %q: %w", id, err)
	}
	return nil
}

// ParkClosedAnswer closes a parked-PR question once its cause is gone.
const ParkClosedAnswer = "the parked PRs resolved"

// ClosePark closes the open parked-PR questions of a task whose cause is gone (see SCENARIOS CH-8).
func (s *Service) ClosePark(ctx context.Context, id model.TaskID) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.CloseTaskQuestions(ctx, id, model.QuestionParked, ParkClosedAnswer)
	})
	if err != nil {
		return fmt.Errorf("owner: close the parked-PR questions of task %q: %w", id, err)
	}
	return nil
}

// GatedClosedAnswer closes a gated question once its PR merged or got the owner's go.
const GatedClosedAnswer = "the PR merged or got the owner's go"

// CloseGated closes the open gated questions of a task whose PR merged or got the go (see SCENARIOS MG-15, MG-16).
func (s *Service) CloseGated(ctx context.Context, id model.TaskID) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.CloseTaskQuestions(ctx, id, model.QuestionGated, GatedClosedAnswer)
	})
	if err != nil {
		return fmt.Errorf("owner: close the gated questions of task %q: %w", id, err)
	}
	return nil
}

// parkedStates are the states in which a task counts as parked.
var parkedStates = []model.TaskState{model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed}

// answerParked records the answer to a parked question; any option but Keep waiting queues a parked fix-lane
// task for a fresh run, Keep waiting leaves every task as it is (see SCENARIOS CH-8).
func (s *Service) answerParked(ctx context.Context, q model.OwnerQuestion, d Delivery, by model.AnsweredBy,
	reason string) (note string, err error) {
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.AnswerQuestion(ctx, q.ID, d.Recorded(), by); err != nil {
			return err
		}
		task, err := tx.Task(ctx, q.TaskID)
		if err != nil {
			return err
		}
		if d.Text != model.ParkedKeep && task.FixLane && slices.Contains(parkedStates, task.State) {
			if err := resumeKeeping(ctx, tx, q.TaskID, reason, nil, model.QuestionBlocker); err != nil {
				return err
			}
		}
		if by != model.AnsweredByFanin {
			return nil
		}
		return recordAutoAnswer(ctx, tx, task, q, d.Text)
	})
	if err != nil {
		return "", fmt.Errorf("owner: answer parked question %q of task %q: %w", q.ID, q.TaskID, err)
	}
	return "", nil
}

// resumeTaskAt is resumeTask for a task read at revision rev; a task written since is store.ErrStaleRevision.
func resumeTaskAt(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, rev int64) error {
	task, err := tx.Task(ctx, q.TaskID)
	if err != nil {
		return err
	}
	if task.State != model.TaskNeedsOwner && task.Revision == rev {
		return nil
	}
	if q.RunID != "" {
		return tx.SetTaskStateAt(ctx, q.TaskID, rev, model.TaskRunning, answeredDetail)
	}
	return tx.SetTaskStateAt(ctx, q.TaskID, rev, model.TaskQueued, answeredDetail)
}

// BudgetClosedAnswer closes a budget question once its task made progress or left the phase.
const BudgetClosedAnswer = "the task moved on"

// CloseBudget closes the open budget questions of a task that made progress (see SCENARIOS WD-28).
func (s *Service) CloseBudget(ctx context.Context, id model.TaskID) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.CloseTaskQuestions(ctx, id, model.QuestionBudget, BudgetClosedAnswer)
	})
	if err != nil {
		return fmt.Errorf("owner: close the budget questions of task %q: %w", id, err)
	}
	return nil
}
