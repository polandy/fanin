package model

import "time"

// LearnEntry is one lesson of a project's lessons memory: the structured fields of a worker's `## Lessons` entry and
// its provenance (SCENARIOS RC-7 to RC-14).
type LearnEntry struct {
	ID      int64
	Project string
	Cause   RedCause
	// Rule is one imperative line; Why one line of reason, empty for an entry without one.
	Rule string
	Why  string
	// Bad and Good are a short wrong and right example, at most three lines each; empty when none was given.
	Bad  string
	Good string
	// Trigger is the check message that shows the lesson applies; empty when none was given.
	Trigger string
	// Check is a command or lint rule that catches the mistake mechanically; empty for none.
	Check    string
	TaskID   TaskID
	PR       int
	MergedAt time.Time
	Hits     int
	LastHit  time.Time
	// Evaluations counts the inconclusive evaluations of the entry's cause since its merge; EvaluatedAt is when the
	// entry was judged effective, zero before (SCENARIOS LR-14).
	Evaluations int
	EvaluatedAt time.Time
}

// LearnOutcome is what the lessons memory did with one lesson of a merged PR.
type LearnOutcome string

// The learn outcomes.
const (
	LearnAdded        LearnOutcome = "added"
	LearnStrengthened LearnOutcome = "strengthened"
	// LearnMalformed is an entry the parser dropped: a missing or unknown field, an unknown cause, an oversized
	// field or an entry past the cap.
	LearnMalformed LearnOutcome = "malformed"
	// LearnRejected is an entry the injection scan refused.
	LearnRejected LearnOutcome = "rejected"
	// LearnEvicted is an entry the memory budget pushed out.
	LearnEvicted LearnOutcome = "evicted"
)

// LearnOutcomes lists every LearnOutcome.
var LearnOutcomes = []LearnOutcome{LearnAdded, LearnStrengthened, LearnMalformed, LearnRejected, LearnEvicted}

// LearnCounts counts the outcomes of one project's lessons memory.
type LearnCounts map[LearnOutcome]int
