package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// openPRs returns the PRs the project's started, unmerged tasks hold open (SCENARIOS CH-8).
func (s *Scheduler) openPRs(ctx context.Context, p config.Project) ([]model.OpenPR, error) {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	var open []model.OpenPR
	for _, t := range tasks {
		if t.State.Terminal() || t.State == model.TaskPostMerge {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return nil, fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
		}
		if o, ok := model.HeldPR(t, runs); ok {
			open = append(open, o)
		}
	}
	return open, nil
}

// pileUp returns the open PR that keeps task from starting; a ci hold's fix task is never kept (SCENARIOS CH-8).
func (s *Scheduler) pileUp(ctx context.Context, p config.Project, task model.Task) (model.OpenPR, bool, error) {
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return model.OpenPR{}, false, err
	}
	fixes, err := s.ciFixes(ctx, p)
	if err != nil {
		return model.OpenPR{}, false, err
	}
	o, capped := model.PileUp(task, open)
	return o, capped && !fixes[task.ID], nil
}

// ciFixes returns the fix tasks of the project's ci holds.
func (s *Scheduler) ciFixes(ctx context.Context, p config.Project) (map[model.TaskID]bool, error) {
	holds, err := s.d.Store.Holds(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	fixes := map[model.TaskID]bool{}
	for _, h := range holds {
		if h.Kind == model.HoldCI {
			fixes[h.FixTask] = true
		}
	}
	return fixes, nil
}

// ciFixSlots is how many slots past max_parallel a ci hold's fix task may take (see SCENARIOS MG-8).
const ciFixSlots = 1

// ciFixTask returns the ready fix task of the project's ci hold that no picker holds and no other hold blocks.
func (s *Scheduler) ciFixTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	fixes, err := s.ciFixes(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	if len(fixes) == 0 {
		return model.Task{}, false, nil
	}
	ready, err := s.d.Store.Ready(ctx, p.Name)
	if err != nil {
		return model.Task{}, false, fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	for _, t := range ready {
		if _, ok := s.picking[t.ID]; ok || !fixes[t.ID] {
			continue
		}
		_, held, err := s.d.Store.DispatchHold(ctx, p.Name, t.ID)
		if err != nil {
			return model.Task{}, false, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
		}
		if !held {
			return t, true, nil
		}
	}
	return model.Task{}, false, nil
}
