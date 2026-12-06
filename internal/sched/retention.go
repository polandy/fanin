package sched

import (
	"context"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// RetentionEvery is how often the telemetry retention pass runs (SCENARIOS OB-17).
const RetentionEvery = 24 * time.Hour

// RetentionRetry is how long a failed retention pass waits before it runs again.
const RetentionRetry = time.Hour

const (
	telemetryPruned          = "sched: telemetry pruned"
	telemetryRetentionFailed = "sched: telemetry retention failed"
)

// pruneTelemetry rolls telemetry older than telemetry_retention into daily sums and deletes it, once per
// RetentionEvery. A failure is logged and retried after RetentionRetry; it fails no step and loses no row.
func (s *Scheduler) pruneTelemetry(ctx context.Context) {
	now := s.d.Clock.Now()
	if now.Before(s.retentionAt) {
		return
	}
	keep := s.d.Config.TelemetryRetention.Std()
	if keep <= 0 {
		keep = model.DefaultTelemetryRetention
	}
	before := now.Add(-keep)
	n, err := s.d.Store.PruneTelemetry(ctx, before)
	if err != nil {
		if ctx.Err() == nil {
			s.d.Log.ErrorContext(ctx, telemetryRetentionFailed, "before", before, "err", err)
		}
		s.retentionAt = now.Add(RetentionRetry)
		return
	}
	s.d.Log.InfoContext(ctx, telemetryPruned, "before", before, "rows", n)
	s.retentionAt = now.Add(RetentionEvery)
}
