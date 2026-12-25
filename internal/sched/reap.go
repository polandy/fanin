package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// reapDetail is the run_state detail of a run the reaper ends because its task ended.
const reapDetail = "ended by the reaper: task %s"

// reapWorkers closes every live worker whose run is terminal or whose task is done or canceled, ending such a run first;
// a run whose worker start or close is in flight is left alone (WD-23).
func (s *Scheduler) reapWorkers(ctx context.Context) error {
	live, err := s.d.Files.Live()
	if err != nil {
		return err
	}
	owned, err := s.panesOwned(ctx)
	if err != nil {
		return err
	}
	for _, id := range live {
		if s.closing[id] || s.spawning[id] != nil {
			continue
		}
		if err := s.reapWorker(ctx, id, owned[id]); err != nil {
			return fmt.Errorf("sched: reap run %s: %w", id, err)
		}
	}
	return nil
}

// panesOwned lists the runs whose pane is an open resource, which the resource reaper closes (SCENARIOS SW-6).
func (s *Scheduler) panesOwned(ctx context.Context) (map[model.RunID]bool, error) {
	owned := map[model.RunID]bool{}
	for _, p := range s.projects {
		open, err := s.d.Store.OpenResources(ctx, p.Name)
		if err != nil {
			return nil, err
		}
		for _, r := range open {
			if r.Kind == model.ResourcePane {
				owned[r.RunID] = true
			}
		}
	}
	return owned, nil
}

// endRun cancels run id unless it is terminal by now: a cancel may end it between the reaper's read and this write.
func (s *Scheduler) endRun(ctx context.Context, id model.RunID, task model.TaskState) error {
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, err := tx.Run(ctx, id)
		if err != nil || run.State.Terminal() {
			return err
		}
		return tx.SetRunState(ctx, id, model.RunCanceled, fmt.Sprintf(reapDetail, task))
	})
}

// reapWorker ends the run id when its task has ended and closes its worker unless the resource reaper owns the pane
// or its host is not up; the pass after it is up closes it (SCENARIOS RH-27).
func (s *Scheduler) reapWorker(ctx context.Context, id model.RunID, owned bool) error {
	run, err := s.d.Store.Run(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return err
	}
	if !task.State.Terminal() && !run.State.Terminal() {
		return nil
	}
	p, ok := s.project(task.Project)
	if !ok {
		return nil
	}
	if !run.State.Terminal() {
		if err := s.endRun(ctx, id, task.State); err != nil {
			return err
		}
		run.State = model.RunCanceled
	}
	if owned {
		return nil
	}
	if run.Worker.Pane == "" {
		return s.d.Files.Closed(id)
	}
	if _, down := s.d.hostDown(run.Worker.Host); down {
		return nil
	}
	s.closePane(ctx, p, run)
	return nil
}
