package model

import "slices"

// StackEnd says how a stack relation ended; empty while it is active (SCENARIOS CH-85 to CH-87).
type StackEnd string

// The ends of a stack relation.
const (
	// StackLanded is a stacked branch that sits on the base after its predecessor's merge.
	StackLanded StackEnd = "landed"
	// StackConflict is a replay onto the base that conflicted and went to the worker.
	StackConflict StackEnd = "conflict"
	// StackOrphaned is a predecessor that ended without a merge.
	StackOrphaned StackEnd = "orphaned"
)

// AllStackEnds lists every StackEnd.
var AllStackEnds = []StackEnd{StackLanded, StackConflict, StackOrphaned}

// EventStackChanged records a step of a task's stack relation; the kind attr names it, the head attr is the synced head
// and the note attr, when set, goes to the task's next run (SCENARIOS CH-78 to CH-88).
const EventStackChanged EventType = "stack_changed"

// StackStep is the kind of a stack_changed event.
type StackStep string

// The steps of a stack relation; the ends carry the name of their StackEnd.
const (
	StackStarted     StackStep = "started"
	StackSynced      StackStep = "synced"
	StackStepLanded  StackStep = StackStep(StackLanded)
	StackStepClash   StackStep = StackStep(StackConflict)
	StackStepOrphans StackStep = StackStep(StackOrphaned)
)

// AllStackSteps lists every StackStep.
var AllStackSteps = []StackStep{StackStarted, StackSynced, StackStepLanded, StackStepClash, StackStepOrphans}

// RunStack is the relation of a run whose branch builds on the PR branch of a task that has not merged yet
// (SCENARIOS CH-78, CH-88).
type RunStack struct {
	RunID   RunID
	TaskID  TaskID
	Project string
	// On is the predecessor; Branch and PR are its PR's.
	On     TaskID
	Branch string
	PR     int
	// Synced is the predecessor head the run's branch holds, Head the newest one known.
	Synced string
	Head   string
	// Told is the newest head compared with the run's files, SentBack the head a done report was sent back for.
	Told     string
	SentBack string
	// Done is the head a done report was accepted at; empty while the worker works.
	Done  string
	Ended StackEnd
}

// Behind reports whether the predecessor's head moved past the synced one.
func (s RunStack) Behind() bool { return s.Head != s.Synced }

// Text is the relation as fanin why and the snapshot show it (SCENARIOS CH-89).
func (s RunStack) Text() string {
	if s.Behind() {
		return "behind " + string(s.On)
	}
	return "stacked on " + string(s.On) + ", in sync with " + ShortHead(s.Synced)
}

// withoutStackPartners drops from prs the task that id is stacked on and the one stacked on id (SCENARIOS CH-78).
func withoutStackPartners(id TaskID, prs []OpenPR) []OpenPR {
	var on TaskID
	for _, o := range prs {
		if o.Task == id {
			on = o.StackOn
		}
	}
	return slices.DeleteFunc(slices.Clone(prs), func(o OpenPR) bool {
		return o.StackOn == id || (on != "" && o.Task == on)
	})
}

// WithoutHolder returns prs without the PR of task on, which a task about to start stacked on it ignores (SCENARIOS CH-78).
func WithoutHolder(prs []OpenPR, on TaskID) []OpenPR {
	return slices.DeleteFunc(slices.Clone(prs), func(o OpenPR) bool { return o.Task == on })
}

// shortHeadLen is how many characters of a head ShortHead keeps.
const shortHeadLen = 7

// ShortHead is the short form of a commit for a text.
func ShortHead(head string) string { return head[:min(shortHeadLen, len(head))] }
