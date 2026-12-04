package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// load is what a project's live runs and pickers hold.
type load struct {
	// used are the slot numbers of the live runs and pickers.
	used map[int]bool
	// busy counts the live runs and pickers that work, so not a run whose task waits on the owner (AW-30).
	busy int
	// taken are the titles of the project's tasks that are no longer queued.
	taken []string
}

// load reads the slots of the project's live runs and adds the slots its pickers hold (concept C-SLOTS).
func (s *Scheduler) load(ctx context.Context, p config.Project) (load, error) {
	l := load{used: map[int]bool{}}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return l, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	for _, t := range tasks {
		if t.State.Terminal() || t.State == model.TaskQueued {
			continue
		}
		l.taken = append(l.taken, t.Title)
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return l, fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
		}
		if n := len(runs); n > 0 && !runs[n-1].State.Terminal() {
			l.used[runs[n-1].Slot] = true
			if !slices.Contains(ownerWaits, t.State) {
				l.busy++
			}
		}
	}
	for _, r := range s.picking {
		if r.project == p.Name {
			l.used[r.slot] = true
			l.busy++
		}
	}
	return l, nil
}

// ownerWaits are the task states whose live run waits on the owner and counts against no slot (AW-30).
var ownerWaits = []model.TaskState{model.TaskNeedsOwner, model.TaskPaused}

// free returns the lowest slot number no live run or picker has, or 0 when max of them work.
func (l load) free(max int) int {
	if l.busy >= max {
		return 0
	}
	slot := 1
	for l.used[slot] {
		slot++
	}
	return slot
}

type reservation struct {
	project string
	slot    int
}
