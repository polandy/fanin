package sched

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// note sends n and records notified or notify_failed.
func (s *Scheduler) note(ctx context.Context, log *slog.Logger, run model.Run, n notify.Note) {
	ev := model.Event{Type: model.EventNotified, Project: n.Project, TaskID: n.TaskID, RunID: run.ID, Detail: n.Text}
	if err := s.d.Notify.Notify(ctx, n); err != nil {
		ev.Type = model.EventNotifyFailed
		ev.Detail = fmt.Sprintf("note on %s failed: %v", n.TaskID, err)
		log.ErrorContext(ctx, "sched: note failed", "err", err)
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil && ctx.Err() == nil {
		log.ErrorContext(ctx, "sched: note event not recorded", "err", err)
	}
}
