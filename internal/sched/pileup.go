package sched

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// openPRs returns the PRs the project's started, unmerged tasks hold, each with its class and, for a parked one,
// its reason and unpark trigger (SCENARIOS CH-8).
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
		o, ok := model.HeldPR(t, runs)
		if !ok {
			continue
		}
		var hold model.Hold
		held := false
		if t.State == model.TaskGating {
			if hold, held, err = s.d.Store.MergeHold(ctx, p.Name, t.ID); err != nil {
				return nil, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
			}
		}
		if o.Class = model.ClassOf(t.State, held); o.Class == model.ClassParked {
			if o.Reason, o.Unpark, err = s.parkOf(ctx, t, hold, held); err != nil {
				return nil, err
			}
		}
		open = append(open, o)
	}
	return open, nil
}

// parkOf says why parked task t waits and what unparks it: a merge hold until it is lifted, a suspect test until its
// fix merges, anything else the owner.
func (s *Scheduler) parkOf(ctx context.Context, t model.Task, hold model.Hold, held bool) (string, model.Unpark, error) {
	if held {
		return fmt.Sprintf("hold %s: %s", hold.ID, hold.Reason), model.UnparkHold, nil
	}
	tests, err := s.d.Store.TaskSuspectWaits(ctx, t.ID)
	if err != nil {
		return "", "", fmt.Errorf("sched: read the suspect waits of %s: %w", t.ID, err)
	}
	if len(tests) > 0 {
		return "red outside the diff: " + strings.Join(tests, ", "), model.UnparkFix, nil
	}
	return string(t.State), model.UnparkOwner, nil
}

// limits are the project's PR limits.
func limits(p config.Project) model.Limits {
	return model.Limits{Active: p.MaxActivePRs, Parked: p.MaxParkedPRs}
}

// admit decides whether task may start; an unreadable store admits nothing (SCENARIOS CH-8).
func (s *Scheduler) admit(ctx context.Context, p config.Project, task model.Task) (model.Admission, error) {
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return model.Admission{}, err
	}
	fixes, err := s.fixLane(ctx, p)
	if err != nil {
		return model.Admission{}, err
	}
	return model.Admit(task, open, limits(p), fixes[task.ID]), nil
}

// fixLane returns the project's fix-lane tasks: the fix tasks of its ci holds and the tasks marked as fix lane.
func (s *Scheduler) fixLane(ctx context.Context, p config.Project) (map[model.TaskID]bool, error) {
	holds, err := s.d.Store.Holds(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	fixes := map[model.TaskID]bool{}
	for _, h := range holds {
		if h.Kind == model.HoldCI && h.FixTask != "" {
			fixes[h.FixTask] = true
		}
	}
	for _, t := range tasks {
		if t.FixLane && !t.State.Terminal() {
			fixes[t.ID] = true
		}
	}
	return fixes, nil
}

// fixLaneBusy is true when a fix-lane task other than except is started or being picked: the lane holds one at a
// time (SCENARIOS CH-8).
func (s *Scheduler) fixLaneBusy(ctx context.Context, p config.Project, fixes map[model.TaskID]bool,
	except model.TaskID) (bool, error) {
	for id := range fixes {
		if id == except {
			continue
		}
		if _, ok := s.picking[id]; ok {
			return true, nil
		}
		t, err := s.d.Store.Task(ctx, id)
		if err != nil {
			return false, fmt.Errorf("sched: read fix-lane task %s of %s: %w", id, p.Name, err)
		}
		if t.State.Terminal() || t.State == model.TaskPostMerge {
			continue
		}
		if t.State != model.TaskQueued {
			return true, nil
		}
		runs, err := s.d.Store.Runs(ctx, id)
		if err != nil {
			return false, fmt.Errorf("sched: read the runs of %s: %w", id, err)
		}
		if len(runs) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// ciFixSlots is how many slots past max_parallel the fix lane's task may take (see SCENARIOS MG-8, CH-8).
const ciFixSlots = 1

// fixLaneTask returns the ready fix-lane task that no picker holds, no hold blocks and no other fix-lane task keeps
// waiting.
func (s *Scheduler) fixLaneTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	fixes, err := s.fixLane(ctx, p)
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
		busy, err := s.fixLaneBusy(ctx, p, fixes, t.ID)
		if err != nil {
			return model.Task{}, false, err
		}
		if busy {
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
