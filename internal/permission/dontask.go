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
var dontAskReason = "fanin: denied: no rule allows this call and this run's permission mode " +
	string(model.PermissionDontAsk) + " asks nobody; instead, %s."

// denyUnasked denies a call no rule covers in a run whose mode asks nobody, and counts it on the run (PM-15).
func (s *Service) denyUnasked(ctx context.Context, run model.Run, h faninmcp.Hook,
	log *slog.Logger) (faninmcp.HookAnswer, error) {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.CountPermissionDenial(ctx, run.ID)
	})
	if err != nil {
		return faninmcp.HookAnswer{}, fmt.Errorf("permission: count the denial of %s for run %q: %w",
			describe(h.Tool, h.Input), run.ID, err)
	}
	log.InfoContext(ctx, "permission: denied at once, the run's mode asks nobody", "tool", h.Tool,
		"mode", string(run.PermissionMode))
	return faninmcp.HookAnswer{Deny: true, Reason: fmt.Sprintf(dontAskReason, formFor(h))}, nil
}
