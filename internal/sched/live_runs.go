package sched

import (
	"context"
	"errors"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// SupersededDetail is the run_state detail of a live run a newer run of its task replaces.
const SupersededDetail = "superseded by a new run of the task"

// endLiveRuns cancels every live run of task and returns them, so a task never has two live runs (SCENARIOS SP-31).
func endLiveRuns(ctx context.Context, tx *store.Tx, task model.TaskID) ([]model.Run, error) {
	runs, err := tx.Runs(ctx, task)
	if err != nil {
		return nil, err
	}
	var ended []model.Run
	for _, r := range runs {
		if r.State.Terminal() {
			continue
		}
		if err := tx.SetRunState(ctx, r.ID, model.RunCanceled, SupersededDetail); err != nil {
			return nil, err
		}
		ended = append(ended, r)
	}
	return ended, nil
}

// closeSuperseded stops the worker of each run a new run replaced.
func (s *Scheduler) closeSuperseded(ctx context.Context, p config.Project, runs []model.Run) {
	for _, old := range runs {
		if stop := s.spawning[old.ID]; stop != nil {
			stop()
		}
		if old.Worker.Pane != "" {
			s.closePane(ctx, p, old)
		}
	}
}

// nextRunNumber is one past the task's latest run, so a failed run's number is never reused (SP-8).
func nextRunNumber(ctx context.Context, tx *store.Tx, task model.TaskID) (int, error) {
	latest, err := tx.LatestRun(ctx, task)
	if errors.Is(err, store.ErrNotFound) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	return latest.Number + 1, nil
}
