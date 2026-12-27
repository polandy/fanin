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
	// Slot is a live run that holds a slot of its host (model.HoldsSlot, SCENARIOS LD-32, LD-25).
	Slot      bool
	StartedAt time.Time
	// Priority is a run of a fix-lane or high task; a learn task's high does not count.
	Priority bool
	RunState model.RunState
	// TaskState is empty for a run whose task cannot be read.
	TaskState model.TaskState
}

// HostRuns returns the runs of every project that are live or started after since, by run id (SCENARIOS LD-10, LD-32).
// It reads no run result and keeps a run without its task, so neither can hide a worker.
func (s *Store) HostRuns(ctx context.Context, since time.Time) ([]HostRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, COALESCE(t.project, ''), r.host, r.state, COALESCE(t.state, ''),
		r.started_at, COALESCE(t.fix_lane OR (t.priority = ? AND instr(t.labels, ?) = 0), 0)
		FROM runs r LEFT JOIN tasks t ON t.id = r.task_id
		WHERE r.state IN (?, ?, ?) OR r.started_at > ? ORDER BY r.id`,
		model.PriorityHigh, `"`+model.LabelLearn+`"`, model.RunStarting, model.RunWorking, model.RunStalled, toDB(since))
	if err != nil {
		return nil, fmt.Errorf("store: read the runs by host: %w", err)
	}
	return scanAll(rows, func(sc scanner) (HostRun, error) {
		var r HostRun
		var at int64
		if err := sc.Scan(&r.Run, &r.Project, &r.Host, &r.RunState, &r.TaskState, &at, &r.Priority); err != nil {
			return r, err
		}
		r.Live = r.RunState == model.RunStarting || r.RunState == model.RunWorking || r.RunState == model.RunStalled
		r.Slot = model.HoldsSlot(model.Task{State: r.TaskState}, model.Run{State: r.RunState})
		r.StartedAt = fromDB(at)
		return r, nil
	})
}
