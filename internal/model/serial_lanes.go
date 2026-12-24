package model

import (
	"fmt"
	"slices"
	"strings"
)

// admitInLanes decides for task t of a serial_parallel lanes project: a holder waits for its lane again, a task that
// continues another holder's PR starts, and any other waits on its lane's holder (SCENARIOS CH-64, CH-77).
func admitInLanes(t Task, prs []OpenPR, limits Limits) Admission {
	switch {
	case slices.ContainsFunc(prs, func(o OpenPR) bool { return o.Task == t.ID }):
		return resumeInLane(t, prs, limits)
	case slices.ContainsFunc(prs, t.continues):
		return Admission{Admit: true}
	}
	return serialLanes(t, prs, limits)
}

// serialLanes admits t beside the holders prs of a serial_parallel lanes project when no holder outside the fix lane
// is in t's lane; holders of other lanes never count against it, so each lane keeps its slot through its merge. A
// holder's or task's unknown lane is the default lane (SCENARIOS CH-64, CH-69). A holder that waits on the owner
// with no green gate or a given-up merge is parked and holds no lane while at most limits.Parked such holders exist (SCENARIOS CH-77).
func serialLanes(t Task, prs []OpenPR, limits Limits) Admission {
	return laneAdmission(t, prs, limits)
}

// resumeInLane admits holder t again when no other holder keeps its lane. A queued one and one that waits on the owner
// never do, so two resumed holders cannot wait on each other (SCENARIOS CH-77).
func resumeInLane(t Task, prs []OpenPR, limits Limits) Admission {
	return laneAdmission(t, prs, limits)
}

// laneAdmission refuses t behind the first holder that keeps its lane.
func laneAdmission(t Task, prs []OpenPR, limits Limits) Admission {
	if i := slices.IndexFunc(prs, laneKeeper(t, prs, limits)); i >= 0 {
		return Admission{Wait: prs[i], Serial: true, Lane: limits.LaneOf(t.Lane)}
	}
	return Admission{Admit: true}
}

// laneKeeper reports whether a holder of prs keeps t's lane from it, by the rule of serialLanes, or of resumeInLane
// when t holds a PR itself.
func laneKeeper(t Task, prs []OpenPR, limits Limits) func(OpenPR) bool {
	lane := limits.LaneOf(t.Lane)
	resumed := slices.ContainsFunc(prs, func(o OpenPR) bool { return o.Task == t.ID })
	var parkable int
	for _, o := range prs {
		if o.AwaitsOwner && o.Class == ClassParked && o.Unpark == UnparkOwner {
			parkable++
		}
	}
	return func(o OpenPR) bool {
		if o.FixLane || limits.LaneOf(o.Lane) != lane {
			return false
		}
		if resumed {
			return !t.continues(o) && !o.Queued && !o.AwaitsOwner
		}
		return !o.AwaitsOwner || parkable > limits.Parked
	}
}

// UnparkOf names what moves a parked task on: the lift of the hold on its merge or of the red base checks it waits on,
// the merge of a suspect test's fix, else the owner. waits are its suspect waits (SCENARIOS CH-38).
func UnparkOf(mergeHeld, undriven bool, waits []string) Unpark {
	switch {
	case mergeHeld:
		return UnparkHold
	case undriven || len(waits) == 0:
		return UnparkOwner
	case slices.ContainsFunc(waits, func(k string) bool { return !strings.HasPrefix(k, HoldCheckKey) }):
		return UnparkFix
	}
	return UnparkHold
}

// OwnerWait is what AwaitsOwner reads about a parked task; an event with Seq 0 is absent.
type OwnerWait struct {
	State  TaskState
	Unpark Unpark
	// LastState is the task's newest task_state event and Verdict its newest gate_verdict event.
	LastState, Verdict Event
}

// OwnerWaitState reports whether a task in state may wait on the owner by AwaitsOwner.
func OwnerWaitState(state TaskState) bool { return state == TaskNeedsOwner || state == TaskPaused }

// AwaitsOwner reports whether a holder waits on the owner and frees its lane: it is needs_owner, or paused with a
// cause that only the owner clears, and its newest gate verdict is not green; a needs_owner whose merge fanind gave up
// frees it whatever the verdict. An unreadable verdict or attribute is an error (SCENARIOS CH-77).
func AwaitsOwner(w OwnerWait) (bool, error) {
	if !OwnerWaitState(w.State) {
		return false, nil
	}
	if w.State == TaskPaused && (w.Unpark != UnparkOwner || TransientStop(w.LastState.Attrs)) {
		return false, nil
	}
	givenUp, marked := w.LastState.Attrs[AttrMergeGivenUp]
	if marked && givenUp != AttrTrue {
		return false, fmt.Errorf("model: read the newest task state: %w: key %q has value %q; use %q", ErrInvalidAttrs,
			AttrMergeGivenUp, givenUp, AttrTrue)
	}
	if w.Verdict.Seq == 0 {
		return true, nil
	}
	v, err := GateVerdictOf(w.Verdict)
	if err != nil {
		return false, fmt.Errorf("model: read the newest gate verdict: %w", err)
	}
	return v.State != VerdictGreen || marked && w.State == TaskNeedsOwner, nil
}
