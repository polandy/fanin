package permission

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// dontAskReason is what a worker denied at once in permission mode dontAsk is told; %s is the form to use instead.
const dontAskReason = "fanin: denied: no rule allows this call and this run's permission mode " +
	string(model.PermissionDontAsk) + " asks nobody; instead, %s."

// unknownModeReason is what a worker is told when its run's permission mode cannot be read; %s is the form to use.
const unknownModeReason = "fanin: denied: no rule allows this call and fanind cannot read the permission mode this " +
	"run started in, so it asks nobody; instead, %s."

// runMode is the permission mode run id started in, read from its run_started event, never from the current config.
func (s *Service) runMode(ctx context.Context, id model.RunID) (model.PermissionMode, error) {
	mode, err := s.d.Store.RunPermissionMode(ctx, id)
	if err != nil {
		return "", fmt.Errorf("permission: read the permission mode of run %q: %w", id, err)
	}
	return mode, nil
}

// denyUnreadMode denies a call no rule covers in a run whose permission mode cannot be read (fail closed).
func denyUnreadMode(ctx context.Context, h faninmcp.Hook, err error, log *slog.Logger) faninmcp.HookAnswer {
	log.WarnContext(ctx, "permission: denied, the run's permission mode is unreadable", "tool", h.Tool, "err", err)
	return faninmcp.HookAnswer{Deny: true, Reason: fmt.Sprintf(unknownModeReason, formFor(h))}
}

// denyUnasked denies a call no rule covers in a run whose mode asks nobody and records one permission_denied event,
// which the run's denial count counts (SCENARIOS PM-15).
func (s *Service) denyUnasked(ctx context.Context, run model.Run, task model.Task, h faninmcp.Hook,
	log *slog.Logger) (faninmcp.HookAnswer, error) {
	call := describe(h.Tool, h.Input)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPermissionDenied, Project: task.Project,
			TaskID: task.ID, RunID: run.ID, Detail: model.CapField(call)})
		return err
	})
	if err != nil {
		return faninmcp.HookAnswer{}, fmt.Errorf("permission: record the denial of %s for run %q: %w", call, run.ID, err)
	}
	log.InfoContext(ctx, "permission: denied at once, the run's mode asks nobody", "tool", h.Tool,
		"mode", string(model.PermissionDontAsk))
	return faninmcp.HookAnswer{Deny: true, Reason: fmt.Sprintf(dontAskReason, formFor(h))}, nil
}
