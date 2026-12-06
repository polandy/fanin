package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// askOwnerErr is askOwner for a failed read: the question is retryable when err is transient (forge.Transient).
func (s *Scheduler) askOwnerErr(ctx context.Context, p config.Project, run model.Run, err error, detail string) error {
	return s.askOwnerRetry(ctx, p, run, forge.Transient(err), fixedDetail(detail))
}
