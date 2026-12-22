package model

import (
	"fmt"
	"slices"
	"strings"
)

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
// cause that only the owner clears, and its newest gate verdict is not green. An unreadable verdict is an error
// (SCENARIOS CH-77).
func AwaitsOwner(w OwnerWait) (bool, error) {
	if !OwnerWaitState(w.State) {
		return false, nil
	}
	if w.State == TaskPaused && (w.Unpark != UnparkOwner || w.LastState.Attrs[AttrRetryable] == AttrTrue) {
		return false, nil
	}
	if w.Verdict.Seq == 0 {
		return true, nil
	}
	v, err := GateVerdictOf(w.Verdict)
	if err != nil {
		return false, fmt.Errorf("model: read the newest gate verdict: %w", err)
	}
	return v.State != VerdictGreen, nil
}
