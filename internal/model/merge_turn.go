package model

import "time"

// EventGreenDiscarded records a green head whose result a further base merge throws away although the PR had been
// caught up with the base before; the ordered merge turn keeps it at zero (SCENARIOS MG-49).
const EventGreenDiscarded EventType = "green_discarded"

// MergeTurn is the place of one gating task in its project's merge line (SCENARIOS MG-44).
type MergeTurn struct {
	TaskID  TaskID
	Project string
	// Position orders the line; it is given at the first green and only grows, so it is no count of the tasks ahead.
	Position  int64
	EnteredAt time.Time
	// Since is when the task took the turn; zero while another task has it.
	Since time.Time
	// Parked marks a task that keeps its position but neither has the turn nor waits for it.
	Parked bool
	// SyncedHead is the green head fanind last merged the base into; empty before the first catch-up.
	SyncedHead string
	// Approved is what the merge was approved with; it does not change while the task waits (SCENARIOS MG-50).
	Approved MergeApproval
}

// MergeApproval is what a merge was approved with when its task joined the line; any difference at the turn ends it
// (SCENARIOS MG-50).
type MergeApproval struct {
	// Head is the approved PR head; empty when unknown.
	Head string
	// Config is the fingerprint of the project config; empty when unknown.
	Config string
	// Go marks a merge that needed the owner's go and got it for Head.
	Go bool
}

// HasTurn reports whether the task has its project's merge turn.
func (t MergeTurn) HasTurn() bool { return !t.Parked && !t.Since.IsZero() }

// MergeLine is the merge line of one project: the task with the turn first, then the waiting ones by position.
// The parked tasks are left out.
type MergeLine []MergeTurn

// MergeLineOf is the merge line of project in turns, which are ordered as Store.MergeTurns returns them.
func MergeLineOf(turns []MergeTurn, project string) MergeLine {
	var line MergeLine
	for _, t := range turns {
		if t.Project != project || t.Parked {
			continue
		}
		if t.HasTurn() {
			line = append(MergeLine{t}, line...)
			continue
		}
		line = append(line, t)
	}
	return line
}

// Holder is the task with the turn; ok is false while nobody has it.
func (l MergeLine) Holder() (t MergeTurn, ok bool) {
	if len(l) == 0 || !l[0].HasTurn() {
		return MergeTurn{}, false
	}
	return l[0], true
}
