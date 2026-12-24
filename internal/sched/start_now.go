package sched

import (
	"cmp"
	"context"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// startNowNote is the fix_admitted detail of a task the owner started now.
const startNowNote = "fix lane task started now by the owner"

// fillFirst watches the parked lane tasks, then starts the start now tasks, ahead of the ordinary pass of fill.
func (s *Scheduler) fillFirst(ctx context.Context, p config.Project) error {
	if err := s.watchFixPark(ctx, p); err != nil {
		return err
	}
	return s.fillStartNow(ctx, p)
}

// fillStartNow starts the project's start now tasks before any other, in lane order: past max_parallel, the fix
// lane's slots, the serial rule and a pause, never past a hold that stops dispatch (SCENARIOS CH-63).
func (s *Scheduler) fillStartNow(ctx context.Context, p config.Project) error {
	for {
		task, ok, err := s.startNowTask(ctx, p)
		if err != nil || !ok {
			return err
		}
		load, err := s.load(ctx, p)
		if err != nil {
			return err
		}
		if _, err := s.startPicked(ctx, p, task, load.anySlot(), load.taken, startNowNote); err != nil {
			return err
		}
	}
}

// startNowTask returns the first startable start now task, in lane order, that no backoff or hold keeps back.
func (s *Scheduler) startNowTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	now, err := s.startNows(ctx)
	if err != nil || len(now) == 0 {
		return model.Task{}, false, err
	}
	v, err := s.view(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	ready, err := s.startable(ctx, p, v)
	if err != nil {
		return model.Task{}, false, err
	}
	backoff, err := s.backingOff(ctx, p.Name)
	if err != nil {
		return model.Task{}, false, err
	}
	slices.SortStableFunc(ready, func(a, b model.Task) int { return cmp.Compare(a.FixLaneSeq, b.FixLaneSeq) })
	for _, t := range ready {
		if !now[t.ID] || backoff[t.ID] {
			continue
		}
		if ok, err := s.startableTask(ctx, p, t, s.dispatchHold); err != nil || ok {
			return t, err == nil, err
		}
	}
	return model.Task{}, false, nil
}
