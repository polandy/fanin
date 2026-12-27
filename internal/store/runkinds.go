package store

import (
	"cmp"
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// LiveRun is a run that has not ended, of whatever project.
type LiveRun struct {
	Run     model.RunID
	Task    model.TaskID
	Project string
	// Kind is the worker kind the run started with, for a run stored without one its task's; empty when neither names one.
	Kind string
}

// LiveRuns returns every run that has not ended, the reported ones included, by run id (SCENARIOS LD-34). It
// keeps a run without its task.
func (s *Store) LiveRuns(ctx context.Context) ([]LiveRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.task_id, COALESCE(t.project, ''), r.worker_kind,
		COALESCE(t.worker_kind, '') FROM runs r LEFT JOIN tasks t ON t.id = r.task_id
		WHERE r.state IN (?, ?, ?, ?) ORDER BY r.id`,
		model.RunStarting, model.RunWorking, model.RunStalled, model.RunReported)
	if err != nil {
		return nil, fmt.Errorf("store: read the live runs: %w", err)
	}
	return scanAll(rows, func(sc scanner) (LiveRun, error) {
		var r LiveRun
		var ofTask string
		if err := sc.Scan(&r.Run, &r.Task, &r.Project, &r.Kind, &ofTask); err != nil {
			return r, err
		}
		r.Kind = cmp.Or(r.Kind, ofTask)
		return r, nil
	})
}
