package owner

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Ask stores q and moves its task to needs_owner in one transition (see SCENARIOS AW-9).
func (s *Service) Ask(ctx context.Context, q model.OwnerQuestion) (string, error) {
	return s.AskWith(ctx, q, nil)
}

// AskWith is Ask that first runs before in the same transition; before may be nil (see SCENARIOS PL-3).
func (s *Service) AskWith(ctx context.Context, q model.OwnerQuestion,
	before func(ctx context.Context, tx *store.Tx) error) (string, error) {
	var id, project string
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if before != nil {
			if err := before(ctx, tx); err != nil {
				return err
			}
		}
		var err error
		id, project, err = ask(ctx, tx, q)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("owner: ask for task %q: %w", q.TaskID, err)
	}
	s.notifyQuestion(ctx, project, id, q)
	return id, nil
}

// ask stores q and moves its task to needs_owner; it returns the question's ID and the task's project.
func ask(ctx context.Context, tx *store.Tx, q model.OwnerQuestion) (string, string, error) {
	task, err := tx.Task(ctx, q.TaskID)
	if err != nil {
		return "", "", err
	}
	if task.State != model.TaskNeedsOwner {
		if err := tx.SetTaskStateCause(ctx, q.TaskID, model.TaskNeedsOwner, q.Cause, askedPrefix+q.Question); err != nil {
			return "", "", err
		}
	}
	id, err := tx.AskQuestion(ctx, q)
	return id, task.Project, err
}

// notifyQuestion pushes a note about the stored question and logs the outcome as an event. A failed push
// is logged and never undoes the question (see SCENARIOS OA-7).
func (s *Service) notifyQuestion(ctx context.Context, project, id string, q model.OwnerQuestion) {
	if s.notifier == nil {
		return
	}
	s.pushNote(ctx, project, id, q, s.notifier.NotifyQuestion)
}

// pushNote sends one note about question id through push and logs the outcome.
func (s *Service) pushNote(ctx context.Context, project, id string, q model.OwnerQuestion,
	push func(ctx context.Context, project, id string, q model.OwnerQuestion) error) {
	ev := model.Event{Type: model.EventNotified, Project: project, TaskID: q.TaskID, RunID: q.RunID,
		Detail: notifiedDetail + id}
	if err := push(ctx, project, id, q); err != nil {
		ev.Type = model.EventNotifyFailed
		ev.Detail = fmt.Sprintf(notifyFailedText, id, err)
		s.log.ErrorContext(ctx, "owner: note failed", "task_id", q.TaskID, "run_id", q.RunID, "project", project, "err", err)
	}
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "owner: note event not recorded", "task_id", q.TaskID, "run_id", q.RunID,
			"project", project, "err", err)
	}
}
