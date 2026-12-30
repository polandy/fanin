package model

// ReviewKind is what a posted review read (SCENARIOS OC-88).
type ReviewKind string

// The review kinds.
const (
	// ReviewWhole read the whole PR.
	ReviewWhole ReviewKind = "whole"
	// ReviewFixDiff read the diff of a fix push after a not-ready review (OC-16).
	ReviewFixDiff ReviewKind = "fix_diff"
	// ReviewNewPart read what is new since a ready review (OC-86).
	ReviewNewPart ReviewKind = "new_part"
	// ReviewCarried ran nothing: a base merge carried the ready review of its first parent (ADR-0002).
	ReviewCarried ReviewKind = "carried"
	// ReviewSkipped ran nothing: the PR changes only review_skip_paths (OC-17).
	ReviewSkipped ReviewKind = "skipped"
)

// AllReviewKinds lists every ReviewKind.
var AllReviewKinds = []ReviewKind{ReviewWhole, ReviewFixDiff, ReviewNewPart, ReviewCarried, ReviewSkipped}
