package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

// load is what a project's live runs and pickers hold.
type load struct {
	// used are the slot numbers of the live runs and pickers.
	used map[int]bool
	// busy counts the live runs and pickers that are not waiting on the owner (AW-30); the stalled-loop check reads it.
	busy int
	// slots counts the runs and pickers that hold a slot of max_parallel: not a task that waits on the owner, gates
	// or merges (CH-9).
	slots int
	// reserved are the slots kept for gate returns that wait for one (CH-10); it is set by fill.
	reserved int
	// taken are the titles of the project's tasks that are no longer queued.
	taken []string
}

// load reads the slots of the project's live runs and adds the slots its pickers hold (concept C-SLOTS).
func (s *Admission) load(ctx context.Context, p config.Project) (load, error) {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return load{used: map[int]bool{}}, err
	}
	return s.loadOf(ctx, p, v)
}

// loadOf is load over a view read just before.
func (s *Admission) loadOf(ctx context.Context, p config.Project, v projectView) (load, error) {
	l := load{used: map[int]bool{}}
	for _, t := range v.tasks {
		if !t.State.Terminal() { // an ended task's live run's slot comes from EndedTaskSlots below
			l.count(t, v.runs[t.ID])
		}
	}
	ended, err := s.slotsOfEnded(ctx, p)
	if err != nil {
		return l, err
	}
	for _, slot := range ended {
		l.used[slot] = true
	}
	for _, r := range s.picking {
		if r.project == p.Name {
			l.used[r.slot] = true
			l.busy++
			l.slots++
		}
	}
	return l, nil
}

// slotsOfEnded returns the slots of the live runs of p's ended tasks, read again only once the store committed a write
// (SCENARIOS SQ-52); the result is read-only.
func (s *Admission) slotsOfEnded(ctx context.Context, p config.Project) ([]int, error) {
	writes := s.d.Store.WriteCount()
	if at, ok := s.endedSlots[p.Name]; ok && at.writes == writes {
		return at.slots, nil
	}
	slots, err := s.d.Store.EndedTaskSlots(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the slots of the ended tasks of %s: %w", p.Name, err)
	}
	s.endedSlots[p.Name] = slotsAt{writes: writes, slots: slots}
	return slots, nil
}

// count adds the open task t and the slot of its live run, if any, to l.
func (l *load) count(t model.Task, runs []model.Run) {
	// a queued task's live run still holds its slot until its next spawn ends it
	passive := t.State == model.TaskQueued
	if !passive {
		l.taken = append(l.taken, t.Title)
	}
	n := len(runs)
	if n == 0 || runs[n-1].State.Terminal() {
		return
	}
	l.used[runs[n-1].Slot] = true
	if passive {
		return
	}
	if !slices.Contains(ownerWaits, t.State) {
		l.busy++
	}
	if model.HoldsSlot(t, runs[n-1]) {
		l.slots++
	}
}

// ownerWaits are the task states whose live run waits on the owner and counts against no slot (AW-30).
var ownerWaits = []model.TaskState{model.TaskNeedsOwner, model.TaskPaused}

// free returns the lowest slot number no live run or picker has, or 0 when max of them hold a slot or are reserved.
func (l load) free(max int) int {
	if l.slots+l.reserved >= max {
		return 0
	}
	return l.anySlot()
}

// anySlot returns the lowest slot number no live run or picker has, whatever max_parallel and the reservations allow;
// a start now task takes it (SCENARIOS CH-63).
func (l load) anySlot() int {
	slot := 1
	for l.used[slot] {
		slot++
	}
	return slot
}

type reservation struct {
	project string
	slot    int
	// host is where the task is counted until its run is written; empty for a planner, which runs on the control host.
	host string
	// class is how the start meets the limits of host.
	class hostload.Class
	// kinds are the worker kinds whose endpoints it holds a session of: the run's and its picker's, or the planner's.
	kinds []string
}
