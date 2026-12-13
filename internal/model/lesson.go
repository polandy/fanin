package model

import "time"

// Lesson sources lead the source of a lesson; the task or milestone ID follows (SCENARIOS QL-25, QL-30).
const (
	LessonSourceReview = "review:"
	LessonSourceRetro  = "retro:"
)

// LessonTextMax is the most bytes of a finding's lesson text (SCENARIOS QL-31).
const LessonTextMax = 200

// Lesson is what a project learned from its reviews and retrospectives, keyed by rule (SCENARIOS QL-25).
type Lesson struct {
	Project string
	Rule    string
	// Text is the one-line lesson; the rule key when no review gave one.
	Text  string
	Layer Layer
	// Source is where the lesson was first seen: LessonSourceReview or LessonSourceRetro plus an ID.
	Source  string
	First   time.Time
	LastHit time.Time
	Hits    int
	// Archived is when the lesson moved to the cold archive; zero for a hot lesson.
	Archived time.Time
	// Proposal is the check task the lesson opened; empty when none.
	Proposal TaskID
}

// Enforceable says a check, not prose, holds the lesson: its rung is the compiler or a check (SCENARIOS QL-29).
func (l Lesson) Enforceable() bool { return l.Layer == LayerCompiler || l.Layer == LayerCheck }

// LessonHit is one sighting of a rule: a review finding or a retrospective.
type LessonHit struct {
	Project string
	Rule    string
	// Text replaces the lesson's text when not empty.
	Text   string
	Layer  Layer
	Source string
}
