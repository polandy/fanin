package model

import "slices"

// StackEnd says how a stack relation ended; empty while it is active (SCENARIOS CH-78).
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

// EventStackChanged records a step of a task's stack relation, with the attrs kind, head and note (SCENARIOS CH-78).
const EventStackChanged EventType = "stack_changed"

// StackStep is the kind of a stack_changed event.
type StackStep string

// The steps of a stack relation; the ends carry the name of their StackEnd.
const (
	StackStarted      StackStep = "started"
	StackSynced       StackStep = "synced"
	StackStepLanded   StackStep = StackStep(StackLanded)
	StackStepConflict StackStep = StackStep(StackConflict)
	StackStepOrphaned StackStep = StackStep(StackOrphaned)
)

// AllStackSteps lists every StackStep.
var AllStackSteps = []StackStep{StackStarted, StackSynced, StackStepLanded, StackStepConflict, StackStepOrphaned}

// RunStack is the relation of a run whose branch builds on the PR branch of a task that has not merged yet.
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

// Text is the relation in words for the owner.
func (s RunStack) Text() string {
	if s.Behind() {
		return "behind " + string(s.On)
	}
	return "stacked on " + string(s.On) + ", in sync with " + ShortHead(s.Synced)
}

// withoutStackPartners drops from prs the task that id is stacked on and the one stacked on id (SCENARIOS CH-79).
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

// WithoutHolder returns prs without the PR of task on, for a task about to start stacked on it (SCENARIOS CH-79).
func WithoutHolder(prs []OpenPR, on TaskID) []OpenPR {
	return slices.DeleteFunc(slices.Clone(prs), func(o OpenPR) bool { return o.Task == on })
}

// shortHeadLen is how many characters of a head ShortHead keeps.
const shortHeadLen = 7

// ShortHead is the short form of a commit for a text.
func ShortHead(head string) string { return head[:min(shortHeadLen, len(head))] }
