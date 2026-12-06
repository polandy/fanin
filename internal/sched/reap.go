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

// reap closes every live worker whose run is terminal or whose task is done or canceled, ending such a run first;
// a run whose worker start or close is in flight is left alone (WD-23).
func (s *Scheduler) reap(ctx context.Context) error {
	live, err := s.d.Files.Live()
	if err != nil {
		return err
	}
	for _, id := range live {
		if s.closing[id] || s.spawning[id] != nil {
			continue
		}
		if err := s.reapRun(ctx, id); err != nil {
			return fmt.Errorf("sched: reap run %s: %w", id, err)
		}
	}
	return nil
}

// reapRun ends and closes the worker of run id when its run or task has ended.
func (s *Scheduler) reapRun(ctx context.Context, id model.RunID) error {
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
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, id, model.RunCanceled, fmt.Sprintf(reapDetail, task.State))
		})
		if err != nil {
			return err
		}
		run.State = model.RunCanceled
	}
	if run.Worker.Pane == "" {
		return s.d.Files.Closed(id)
	}
	s.closePane(ctx, p, run)
	return nil
}
