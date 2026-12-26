package model

import (
	"slices"
	"strings"
	"time"
)

// EventReviewRequested records a fresh review fanind asked for on an unchanged head; attrs head and reason
// (SCENARIOS OC-63 to OC-65).
const EventReviewRequested EventType = "review_requested"

// FactTestFirst names the test-first order of a PR's commits, which fanind computes for its review (SCENARIOS OC-60).
const FactTestFirst = "test-first"

// AllFacts lists every computed fact a review records.
var AllFacts = []string{FactTestFirst}

// factWords are the words a legacy blocker uses for each fact, for a review that recorded no facts.
var factWords = map[string][]string{FactTestFirst: {"test-first", "test first", "commit order", "commit-order"}}

// Fact is one verdict fanind computed for a PR head and stated to its review as a fact (SCENARIOS OC-63).
type Fact struct {
	Name string `json:"name"`
	// Pass is false when the fact counts against the PR, as a broken test-first order.
	Pass bool `json:"pass"`
	// Reason names what the verdict rests on, as the commits.
	Reason string `json:"reason,omitempty"`
}

// AttrFailedFacts lists the facts a review_result saw failing, comma-separated (SCENARIOS OC-63).
const AttrFailedFacts = "failed_facts"

// The reasons of a review_requested event (SCENARIOS OC-63 to OC-65).
const (
	// ReviewRequestFact is a review that rested on a fact that now passes on the same head.
	ReviewRequestFact = "fact"
	// ReviewRequestResume is an owner resume of a task paused on a not-ready review of an unchanged head.
	ReviewRequestResume = "resume"
	// ReviewRequestRestart is a fanind start that found a paused task's failed fact passing.
	ReviewRequestRestart = "restart"
)

// AllReviewRequests lists every review_requested reason.
var AllReviewRequests = []string{ReviewRequestFact, ReviewRequestResume, ReviewRequestRestart}

// FailedFacts is the names of the failed facts of fs, in order.
func FailedFacts(fs []Fact) []string {
	var out []string
	for _, f := range fs {
		if !f.Pass {
			out = append(out, f.Name)
		}
	}
	return out
}

// FactsNone is the AttrFailedFacts value of a review whose facts all passed.
const FactsNone = "none"

// JoinFacts is the AttrFailedFacts value of names.
func JoinFacts(names []string) string {
	if len(names) == 0 {
		return FactsNone
	}
	return strings.Join(names, ",")
}

// SplitFacts reads an AttrFailedFacts value.
func SplitFacts(v string) []string {
	if v == FactsNone || v == "" {
		return nil
	}
	return strings.Split(v, ",")
}

// FactsNamedBy is the facts the open blockers of l name in their summary or evidence, for a review that recorded
// none.
func FactsNamedBy(l []Blocker) []string {
	var out []string
	for _, name := range AllFacts {
		if slices.ContainsFunc(l, func(b Blocker) bool { return b.Open() && namesFact(b, name) }) {
			out = append(out, name)
		}
	}
	return out
}

func namesFact(b Blocker, name string) bool {
	text := strings.ToLower(b.Summary + " " + b.Evidence)
	return slices.ContainsFunc(factWords[name], func(w string) bool { return strings.Contains(text, w) })
}

// FoundBy names who found the defect a task fixes; empty when unknown (SCENARIOS SF-100).
type FoundBy string

// The finders of a defect (SCENARIOS SF-100 to SF-107).
const (
	// FoundByCIMain is a red on the base branch after a merge: the fix task of a ci hold.
	FoundByCIMain FoundBy = "ci_main"
	// FoundByGateOther is a red outside the diff of another PR.
	FoundByGateOther FoundBy = "gate_other"
	// FoundByReviewFollowUp is a follow-up blocker of a review.
	FoundByReviewFollowUp FoundBy = "review_follow_up"
	// FoundByAcceptance is a milestone acceptance or another acceptance check.
	FoundByAcceptance FoundBy = "acceptance"
	// FoundByOwner is the owner.
	FoundByOwner FoundBy = "owner"
	// FoundByProduction is a defect seen in production.
	FoundByProduction FoundBy = "production"
)

// AllFoundBy lists every non-empty FoundBy.
var AllFoundBy = []FoundBy{FoundByCIMain, FoundByGateOther, FoundByReviewFollowUp, FoundByAcceptance, FoundByOwner,
	FoundByProduction}

// ParseFoundBy reads a found_by value; empty is no finder, another unknown one is ErrUnknownValue naming the six.
func ParseFoundBy(s string) (FoundBy, error) {
	if s == "" {
		return "", nil
	}
	return parse("found_by", s, AllFoundBy)
}

// EscapeRow is one task with a finder, by its creation, as the stats read it (SCENARIOS SF-104).
type EscapeRow struct {
	TaskID  TaskID
	Project string
	FoundBy FoundBy
	At      time.Time
}
