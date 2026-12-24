package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// consumePauseOf consumes the pending pause of p for a worker of task; a fix-lane task never consumes it.
func consumePauseOf(ctx context.Context, tx *store.Tx, p config.Project, task model.Task) (bool, error) {
	if task.FixLane {
		return false, nil
	}
	return tx.ConsumePause(ctx, p.Name)
}

// fillPausedLane starts the one expedited fix-lane task a paused project may run; the pause stays in force for every
// other task and no outcome of the fix task lifts it.
func (s *Scheduler) fillPausedLane(ctx context.Context, p config.Project) error {
	load, err := s.load(ctx, p)
	if err != nil {
		return err
	}
	if err := s.reserveReturns(ctx, p, &load); err != nil {
		return err
	}
	slot := load.free(p.MaxParallel + laneSlots(p))
	if slot == 0 {
		return nil
	}
	task, ok, err := s.pickInOrder(ctx, p, s.pausedLaneTask)
	if err != nil || !ok {
		return err
	}
	if start, err := s.quotaGate(ctx, p, task); err != nil || !start {
		return err
	}
	if err := s.begin(ctx, p, task, slot, load.taken); err != nil {
		return err
	}
	return s.appendFixEvent(ctx, p, task.ID, model.EventFixAdmitted, "fix lane task started", nil)
}

// pausedLaneTask is fixLaneTask while no other task holds the lane.
func (s *Scheduler) pausedLaneTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	task, ok, err := s.fixLaneTask(ctx, p)
	if err != nil || !ok {
		return model.Task{}, false, err
	}
	fixes, err := s.fixLane(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	others, err := s.laneHolders(ctx, p, fixes, task.ID)
	return task, err == nil && len(others) == 0, err
}
