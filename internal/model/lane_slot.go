package model

import (
	"slices"
)

// LaneFix is the lane name of a project's fix lane in the recorded lane slots (SCENARIOS FX-4).
const LaneFix = "fix"

// LeavesLane reports whether a task moving to state to gives its lane slot up: it ends, merges, or parks on the
// owner (SCENARIOS FX-4). A resumed task takes a slot again only when its next run starts.
func LeavesLane(to TaskState) bool {
	switch to {
	case TaskPostMerge, TaskNeedsOwner, TaskPaused, TaskFailed:
		return true
	}
	return to.Terminal()
}

// EventSchedInvariantViolated records a wait cycle or a stale lane occupant the scheduler found and healed where it
// can; the kind attr names which (SCENARIOS FX-5, FX-6).
const EventSchedInvariantViolated EventType = "sched_invariant_violated"

// InvariantKind names a scheduler invariant violation (SCENARIOS FX-5, FX-6).
type InvariantKind string

// The invariant kinds.
const (
	// InvariantWaitCycle is a cycle in the waits-for graph.
	InvariantWaitCycle InvariantKind = "wait_cycle"
	// InvariantStaleOccupant is a lane slot whose occupant has no active run while tasks wait on the lane.
	InvariantStaleOccupant InvariantKind = "stale_occupant"
)

// AllInvariantKinds lists every InvariantKind.
var AllInvariantKinds = []InvariantKind{InvariantWaitCycle, InvariantStaleOccupant}

// WaitsFor is the scheduler's waits-for graph: each task maps to the tasks it waits on (SCENARIOS FX-6).
type WaitsFor map[TaskID][]TaskID

// Add records that from waits on to; a task never waits on itself and an edge is kept once.
func (g WaitsFor) Add(from, to TaskID) {
	if from == to || slices.Contains(g[from], to) {
		return
	}
	g[from] = append(g[from], to)
}

// Cycle returns one cycle of g, starting at its smallest task ID, or nil when g has none. The walk visits the tasks
// and their edges in ID order, so the same graph always names the same cycle.
func (g WaitsFor) Cycle() []TaskID {
	w := cycleWalk{g: g, mark: map[TaskID]walkMark{}}
	ids := make([]TaskID, 0, len(g))
	for id := range g {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if w.mark[id] != walkUnseen {
			continue
		}
		if c := w.walk(id); c != nil {
			return c
		}
	}
	return nil
}

// walkMark is the state of a task in a cycle walk.
type walkMark int

// The walk marks: not reached, on the current path, fully walkDone.
const (
	walkUnseen walkMark = iota
	walkOnPath
	walkDone
)

// cycleWalk is one depth-first walk of a waits-for graph.
type cycleWalk struct {
	g    WaitsFor
	mark map[TaskID]walkMark
	path []TaskID
}

// walk follows id's edges in ID order and returns the first cycle it closes, nil for none.
func (w *cycleWalk) walk(id TaskID) []TaskID {
	w.mark[id] = walkOnPath
	w.path = append(w.path, id)
	next := slices.Clone(w.g[id])
	slices.Sort(next)
	for _, n := range next {
		if w.mark[n] == walkOnPath {
			return rotate(w.path[slices.Index(w.path, n):])
		}
		if w.mark[n] != walkUnseen {
			continue
		}
		if c := w.walk(n); c != nil {
			return c
		}
	}
	w.mark[id] = walkDone
	w.path = w.path[:len(w.path)-1]
	return nil
}

// rotate returns a copy of cycle that starts at its smallest task ID.
func rotate(cycle []TaskID) []TaskID {
	i := slices.Index(cycle, slices.Min(cycle))
	return append(slices.Clone(cycle[i:]), cycle[:i]...)
}
