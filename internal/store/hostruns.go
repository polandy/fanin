package store

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// HostRun is one run as the load of its host sees it.
type HostRun struct {
	Run     model.RunID
	Project string
	// Host is the host of the run; empty for one that recorded none.
	Host string
	// Live is a run whose worker lives.
	Live      bool
	StartedAt time.Time
	// Priority is a run of a fix-lane or high task.
	Priority bool
	RunState model.RunState
	// TaskState is empty for a run whose task cannot be read.
	TaskState model.TaskState
}

// HostRuns returns the runs of every project that are live or started after since, by run id (SCENARIOS LD-10, LD-24).
// It reads no run result and keeps a run without its task, so neither can hide a worker.
func (s *Store) HostRuns(ctx context.Context, since time.Time) ([]HostRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, COALESCE(t.project, ''), r.host, r.state IN (?, ?, ?), r.started_at,
		COALESCE(t.fix_lane OR t.priority = ?, 0), r.state, COALESCE(t.state, '')
		FROM runs r LEFT JOIN tasks t ON t.id = r.task_id
		WHERE r.state IN (?, ?, ?) OR r.started_at > ? ORDER BY r.id`,
		model.RunStarting, model.RunWorking, model.RunStalled, model.PriorityHigh,
		model.RunStarting, model.RunWorking, model.RunStalled, toDB(since))
	if err != nil {
		return nil, fmt.Errorf("store: read the runs by host: %w", err)
	}
	return scanAll(rows, func(sc scanner) (HostRun, error) {
		var r HostRun
		var at int64
		if err := sc.Scan(&r.Run, &r.Project, &r.Host, &r.Live, &at, &r.Priority, &r.RunState, &r.TaskState); err != nil {
			return r, err
		}
		r.StartedAt = fromDB(at)
		return r, nil
	})
}
