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
	ciRetentionFailed        = "sched: CI retention failed"
	storageMaintained        = "sched: storage maintained"
	walCheckpointBusy        = "sched: wal checkpoint busy, retrying"
	storageMaintenanceFailed = "sched: storage maintenance failed"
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
	if err := s.d.Store.PruneCI(ctx); err != nil {
		if ctx.Err() == nil {
			s.d.Log.ErrorContext(ctx, ciRetentionFailed, "err", err)
		}
		s.retentionAt = now.Add(RetentionRetry)
		return
	}
	s.retentionAt = now.Add(RetentionEvery)
	s.maintainStorage(ctx, now)
}

// maintainStorage ends the retention pass: it truncates the WAL and gives deleted pages back. A checkpoint a reader
// blocks, or a failure, is logged and brings the pass forward to RetentionRetry; it fails no step.
func (s *Scheduler) maintainStorage(ctx context.Context, now time.Time) {
	m, err := s.d.Store.Maintain(ctx)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			s.d.Log.ErrorContext(ctx, storageMaintenanceFailed, "err", err)
		}
	case m.Busy:
		s.d.Log.WarnContext(ctx, walCheckpointBusy, "wal_before", m.WALBefore, "wal_after", m.WALAfter, "retry", RetentionRetry)
	default:
		s.d.Log.InfoContext(ctx, storageMaintained, "wal_before", m.WALBefore, "wal_after", m.WALAfter,
			"pages_freed", m.PagesFreed, "freelist", m.Freelist)
		return
	}
	s.retentionAt = now.Add(RetentionRetry)
}
