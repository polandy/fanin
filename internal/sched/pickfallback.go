package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// recordPickFallback counts a pick the model made because the todo file did not parse (SCENARIOS PK-11).
func (s *Scheduler) recordPickFallback(ctx context.Context, p config.Project, id model.TaskID, perr error) error {
	detail := "todo file unusable, the model picked"
	if perr != nil {
		detail += ": it failed"
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPickFallback, Project: p.Name, TaskID: id, Detail: detail})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the pick fallback of task %s: %w", id, err)
	}
	return nil
}
