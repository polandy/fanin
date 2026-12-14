package report

import (
	"context"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// heartbeat writes a telemetry row of kind, which wakes nothing (SCENARIOS OB-15). A stalled run's heartbeat also
// moves the run back to working.
func (s *Service) heartbeat(ctx context.Context, id model.RunID, token string, kind model.TelemetryKind) error {
	return s.signOfWork(ctx, id, token, func(ctx context.Context, tx *store.Tx, run model.Run, project string) error {
		return tx.AddTelemetry(ctx, model.Telemetry{Project: project, TaskID: run.TaskID, RunID: id, Kind: kind})
	})
}

// beatSince reports whether run's last tool-call heartbeat was recorded less than HookEvery before now.
func (s *Service) beatSince(id model.RunID, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, ok := s.beats[id]
	return ok && now.Sub(last) < HookEvery
}
