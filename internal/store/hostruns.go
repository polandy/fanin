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
	Live bool
	// Slot is a live run that holds a slot of its host (model.HoldsSlot, SCENARIOS LD-25).
	Slot      bool
	StartedAt time.Time
	// Priority is a run of a fix-lane or high task.
	Priority bool
}

// HostRuns returns the runs of every project that are live or started after since, by run id (SCENARIOS LD-10). It
// reads no run result, so one that does not decode cannot hide a worker.
func (s *Store) HostRuns(ctx context.Context, since time.Time) ([]HostRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, t.project, r.host, r.state, t.state, r.started_at,
		t.fix_lane OR t.priority = ? FROM runs r JOIN tasks t ON t.id = r.task_id
		WHERE r.state IN (?, ?, ?) OR r.started_at > ? ORDER BY r.id`,
		model.PriorityHigh, model.RunStarting, model.RunWorking, model.RunStalled, toDB(since))
	if err != nil {
		return nil, fmt.Errorf("store: read the runs by host: %w", err)
	}
	return scanAll(rows, func(sc scanner) (HostRun, error) {
		var r HostRun
		var run model.Run
		var task model.Task
		var at int64
		if err := sc.Scan(&r.Run, &r.Project, &r.Host, &run.State, &task.State, &at, &r.Priority); err != nil {
			return r, err
		}
		r.Live = run.State == model.RunStarting || run.State == model.RunWorking || run.State == model.RunStalled
		r.Slot = model.HoldsSlot(task, run)
		r.StartedAt = fromDB(at)
		return r, nil
	})
}
