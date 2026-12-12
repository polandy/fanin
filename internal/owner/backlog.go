package owner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ErrNotBacklog is a promote of a task that is not in the backlog.
var ErrNotBacklog = errors.New("owner: task is not in the backlog")

// PromoteDetail starts the task_state detail of a promote; the owner's reason follows when given.
const PromoteDetail = "promoted from the backlog by the owner"

// DropReason is the reason of a drop that gives none.
const DropReason = "dropped from the backlog by the owner"

// Drop cancels the backlog task id for good; a task that is not in the backlog is ErrNotBacklog (see SCENARIOS CH-15).
func (s *Service) Drop(ctx context.Context, id model.TaskID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = DropReason
	}
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		if task.State != model.TaskBacklog {
			return fmt.Errorf("%w: task %q is %s; only a backlog task is dropped, cancel the others", ErrNotBacklog, id, task.State)
		}
		_, err = cancelTx(ctx, tx, id, "", reason, false)
		return err
	}); err != nil {
		return fmt.Errorf("owner: drop task %q: %w", id, err)
	}
	return nil
}

// Promote moves the backlog task id to queued, so the scheduler may pick it (see SCENARIOS CH-14).
func (s *Service) Promote(ctx context.Context, id model.TaskID, reason string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		if task.State != model.TaskBacklog {
			return fmt.Errorf("%w: task %q is %s; only a backlog task is promoted", ErrNotBacklog, id, task.State)
		}
		detail := PromoteDetail
		if r := strings.TrimSpace(reason); r != "" {
			detail += ": " + r
		}
		return tx.SetTaskState(ctx, id, model.TaskQueued, detail)
	}); err != nil {
		return fmt.Errorf("owner: promote task %q: %w", id, err)
	}
	return nil
}
