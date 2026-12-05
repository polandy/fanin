package model

import (
	"errors"
	"fmt"
)

// MaxSupersedeHops is the longest superseded_by chain a wait follows (see SCENARIOS CH-17).
const MaxSupersedeHops = 16

// The errors of a superseded_by chain that has no end; a wait on it is an error, never a guess (CH-17).
var (
	ErrSupersedeCycle   = errors.New("model: superseded_by chain is a cycle")
	ErrSupersedeTooLong = errors.New("model: superseded_by chain is too long")
)

// Superseded reports whether t is failed or canceled and names its replacement, so a wait on it moves on.
func (t Task) Superseded() bool {
	return (t.State == TaskFailed || t.State == TaskCanceled) && t.SupersededBy != ""
}

// ResolveAfter follows superseded_by from id to the end of the chain: the first task that is not superseded. A
// cycle or more than MaxSupersedeHops hops is an error; lookup errors pass through (see SCENARIOS CH-17).
func ResolveAfter(id TaskID, lookup func(TaskID) (Task, error)) (Task, error) {
	seen := map[TaskID]bool{}
	for hops := 0; ; hops++ {
		t, err := lookup(id)
		if err != nil {
			return Task{}, err
		}
		if !t.Superseded() {
			return t, nil
		}
		seen[id] = true
		if seen[t.SupersededBy] {
			return Task{}, fmt.Errorf("%w: %s comes back to %s; point one of them at a live task with fanin task supersede",
				ErrSupersedeCycle, id, t.SupersededBy)
		}
		if hops == MaxSupersedeHops {
			return Task{}, fmt.Errorf("%w: more than %d hops from %s; supersede the old task by the end of the chain",
				ErrSupersedeTooLong, MaxSupersedeHops, id)
		}
		id = t.SupersededBy
	}
}
