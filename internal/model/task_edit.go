package model

import (
	"slices"
	"time"
)

// The fields an edit of a never-started task may change, as task_edited and the API name them (SCENARIOS IN-7).
const (
	EditFieldText     = "text"
	EditFieldTitle    = "title"
	EditFieldModel    = "model"
	EditFieldPriority = "priority"
	EditFieldAfter    = "after"
	// EditFieldLane is the field of the owner's re-tag of a queued task's lane (SCENARIOS CH-66).
	EditFieldLane = "lane"
)

// EditDetail starts the task_edited detail; the changed fields follow, comma-separated (SCENARIOS IN-7).
const EditDetail = "edited: "

// TaskText is the editable part of a task: its text, title, owner model, priority and waits (SCENARIOS IN-7).
type TaskText struct {
	Title    string
	Prompt   string
	Model    string
	Priority Priority
	After    []TaskID
	// AfterVerified is the part of After at the verified level (SCENARIOS CH-64).
	AfterVerified []TaskID
	// AfterStarted is the part of After at the started level (SCENARIOS CH-95).
	AfterStarted []TaskID
}

// Text returns the editable part of t.
func (t Task) Text() TaskText {
	return TaskText{Title: t.Title, Prompt: t.Prompt, Model: t.OwnerModel, Priority: t.Priority, After: t.After,
		AfterVerified: t.AfterVerified, AfterStarted: t.AfterStarted}
}

// Changed lists the fields in which next differs from t, in the order of the EditField constants.
func (t TaskText) Changed(next TaskText) []string {
	var out []string
	for _, c := range []struct {
		field string
		diff  bool
	}{
		{EditFieldText, t.Prompt != next.Prompt}, {EditFieldTitle, t.Title != next.Title},
		{EditFieldModel, t.Model != next.Model}, {EditFieldPriority, t.Priority != next.Priority},
		{EditFieldAfter, !slices.Equal(t.After, next.After) || !slices.Equal(t.AfterVerified, next.AfterVerified) ||
			!slices.Equal(t.AfterStarted, next.AfterStarted)},
	} {
		if c.diff {
			out = append(out, c.field)
		}
	}
	return out
}

// TaskEdit is one edit of a never-started task: who made it, the fields it changed and their values before it
// (SCENARIOS IN-7).
type TaskEdit struct {
	Seq    int64
	TaskID TaskID
	At     time.Time
	Actor  string
	Fields []string
	Before TaskText
}

// EditableState reports whether a task in state s may be edited once it never started: queued or backlog (IN-8).
func EditableState(s TaskState) bool { return s == TaskQueued || s == TaskBacklog }
