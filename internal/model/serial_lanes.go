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
		return laneAdmission(t, prs, limits)
	case slices.ContainsFunc(prs, t.continues):
		return Admission{Admit: true}
	}
	return laneAdmission(t, prs, limits)
}

// laneAdmission admits t beside the holders prs of a serial_parallel lanes project when none keeps its lane, else
// refuses it behind the first that does; holders of other lanes never count against it, so each lane keeps its slot
// through its merge (SCENARIOS CH-64).
func laneAdmission(t Task, prs []OpenPR, limits Limits) Admission {
	if i := slices.IndexFunc(prs, laneKeeper(t, prs, limits)); i >= 0 {
		return Admission{Wait: prs[i], Serial: true, Lane: limits.LaneOf(t.Lane)}
	}
	return Admission{Admit: true}
}

// laneKeeper reports whether a holder of prs keeps t's lane from it: one outside the fix lane in that lane, an
// unknown lane being the default one (SCENARIOS CH-64, CH-69). A holder that waits on the owner holds no lane; Admit
// takes such holders out before a new task gets here (SCENARIOS CH-111). A t that holds a PR itself is never kept by a
// queued or an owner-waiting one, so two resumed holders cannot wait on each other (SCENARIOS CH-77).
func laneKeeper(t Task, prs []OpenPR, limits Limits) func(OpenPR) bool {
	lane := limits.LaneOf(t.Lane)
	resumed := slices.ContainsFunc(prs, func(o OpenPR) bool { return o.Task == t.ID })
	return func(o OpenPR) bool {
		if o.FixLane || limits.LaneOf(o.Lane) != lane {
			return false
		}
		return !resumed || !t.continues(o) && !o.Queued && !o.AwaitsOwner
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

// OwnerWait is what AwaitsOwner reads about a holder; an event with Seq 0 is absent.
type OwnerWait struct {
	State  TaskState
	Unpark Unpark
	// LastState, Verdict, Go, Carried, Ended and Resumed are the task's newest task_state, gate_verdict, owner_go,
	// go_carried, go_ended and task_resumed event.
	LastState, Verdict, Go, Carried, Ended, Resumed Event
	// GoAsked marks an open gated question of the task and GoHead is the head it was asked for (SCENARIOS MG-34).
	GoAsked bool
	GoHead  string
}

// OwnerWaitState reports whether a task in state may wait on the owner by AwaitsOwner.
func OwnerWaitState(state TaskState) bool {
	return state == TaskNeedsOwner || state == TaskPaused || state == TaskGating
}

// AwaitsOwner reports whether a holder's next step is the owner's: it is needs_owner whatever its verdict, paused with
// a cause only the owner clears and no green verdict, or gating with a green verdict that is ready for the go or
// that an open gated question for its head asks about and no go stands for it, or a red guarded-path verdict. An
// unreadable verdict is an error (SCENARIOS CH-77, CH-110).
func AwaitsOwner(w OwnerWait) (bool, error) {
	switch {
	case w.State == TaskNeedsOwner:
		return true, nil
	case w.State == TaskPaused && (w.Unpark != UnparkOwner || TransientStop(w.LastState.Attrs)):
		return false, nil
	case !OwnerWaitState(w.State), w.State == TaskGating && w.Verdict.Seq == 0:
		return false, nil
	case w.Verdict.Seq == 0:
		return true, nil
	}
	v, err := GateVerdictOf(w.Verdict)
	if err != nil {
		return false, fmt.Errorf("model: read the newest gate verdict: %w", err)
	}
	if w.State == TaskPaused {
		return v.State != VerdictGreen, nil
	}
	if v.State == VerdictGreen {
		return (v.Ready || w.GoAsked && w.GoHead == v.Head) && !goStands(w, v.Head), nil
	}
	return v.State == VerdictRed && v.Reason == ReasonGuardedPath, nil
}

// goStands reports whether the newest go of w, given or carried and neither ended nor dropped by a resume since, is
// for head; a go that names no head stands for any (SCENARIOS MG-43, CH-110).
func goStands(w OwnerWait, head string) bool {
	g := w.Go
	if w.Carried.Seq > g.Seq {
		g = w.Carried
	}
	if g.Seq == 0 || g.Seq < max(w.Ended.Seq, w.Resumed.Seq) {
		return false
	}
	h := g.Attrs[AttrHead]
	return h == "" || h == head
}
