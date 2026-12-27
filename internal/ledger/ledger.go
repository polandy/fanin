// Package ledger decides one review round of a PR's blocker ledger: which blockers are admitted, whether the round
// made progress and whether the task escalates (SCENARIOS OC-25 to OC-27). It reads and writes nothing.
package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// The review budget.
const (
	// MaxRounds is the hard cap on review rounds of one task.
	MaxRounds = 6
	// MaxStalled is the number of consecutive rounds without progress that escalates.
	MaxStalled = 2
)

// Escalation says why a task goes to the owner after a round.
type Escalation string

// The escalations.
const (
	EscalationNone    Escalation = ""
	EscalationStalled Escalation = "no-progress"
	EscalationCap     Escalation = "cap"
)

// Outcome is the ledger after one round.
type Outcome struct {
	// Ledger is every blocker of the PR, in the order they were raised.
	Ledger []model.Blocker
	// FollowUps are the blockers first raised this round as follow-up, demoted ones included; each with a
	// valid impact becomes a task.
	FollowUps []model.Blocker
	// Decisions are the open owner-decision blockers first raised this round.
	Decisions []model.Blocker
	// Demoted are the IDs of late blockers that were turned into follow-ups.
	Demoted  []string
	Progress model.BlockerProgress
	// Counted is true when the round used budget: the open blocking set did not shrink.
	Counted  bool
	Escalate Escalation
}

// Apply merges the blockers of a review round into prev. A known blocker takes only its status and evidence, with the
// head it was given on, from the review, unless the owner accepted it; one the review leaves out stays open. A blocker
// fanind raises itself replaces a known one of its ID, unless the owner accepted fanind's own; a reviewer's entry with
// an OwnPrefix ID fanind never raised enters under ReviewerID, and two entries of one ID are merged (see merge). From
// round 2 a new blocker is admitted only when it lies in the fix diff, is critical or quotes a project rule; any other becomes a follow-up. Round 1 is the baseline and counts nothing; a
// later round counts when blockers stand and their number did not shrink.
func Apply(prev []model.Blocker, st model.BlockerProgress, reported []model.Blocker) Outcome {
	round := st.Rounds + 1
	known := make(map[string]bool, len(prev))
	for _, b := range prev {
		known[b.ID] = true
	}
	reported = strongest(rename(reported, known))
	byID := make(map[string]model.Blocker, len(reported))
	for _, r := range reported {
		byID[r.ID] = r
	}
	out := Outcome{Ledger: slices.Clone(prev)}
	for i, b := range out.Ledger {
		if r, ok := byID[b.ID]; ok {
			out.Ledger[i] = refresh(b, r)
		}
	}
	for _, r := range reported {
		if known[r.ID] {
			continue
		}
		known[r.ID] = true
		r.Round = round
		if round > 1 && r.Open() && !admitted(r) {
			r.Class = model.BlockerFollowUp
			out.Demoted = append(out.Demoted, r.ID)
		}
		switch r.Class {
		case model.BlockerFollowUp:
			out.FollowUps = append(out.FollowUps, r)
		case model.BlockerOwnerDecision:
			if r.Open() {
				out.Decisions = append(out.Decisions, r)
			}
		}
		out.Ledger = append(out.Ledger, r)
	}
	before, after := openBlocking(prev), openBlocking(out.Ledger)
	out.Progress = model.BlockerProgress{Rounds: round, Stalled: st.Stalled}
	switch {
	case round > 1 && after > 0 && after >= before:
		out.Counted = true
		out.Progress.Stalled++
	case after < before:
		out.Progress.Stalled = 0
	}
	switch {
	case after == 0:
	case out.Progress.Stalled >= MaxStalled:
		out.Escalate = EscalationStalled
	case round >= MaxRounds:
		out.Escalate = EscalationCap
	}
	return out
}

// rename moves a reviewer's entry with an OwnPrefix ID that is neither fanind's nor known to ReviewerID.
func rename(reported []model.Blocker, known map[string]bool) []model.Blocker {
	out := slices.Clone(reported)
	for i, b := range out {
		if Own(b) && !b.Fanind && !known[b.ID] {
			out[i].ID = ReviewerID(b.ID)
		}
	}
	return out
}

// strongest keeps one entry per ID, at the place of its first, merged so that no field is weaker than in either.
func strongest(reported []model.Blocker) []model.Blocker {
	at := make(map[string]int, len(reported))
	out := make([]model.Blocker, 0, len(reported))
	for _, r := range reported {
		if i, ok := at[r.ID]; ok {
			out[i] = merge(out[i], r)
			continue
		}
		at[r.ID] = len(out)
		out = append(out, r)
	}
	return out
}

// merge is two entries of one ID: the text of the stronger (see stronger), the higher class and impact, in_fix_diff
// of either and a rule quote of either.
func merge(a, b model.Blocker) model.Blocker {
	out, other := a, b
	if stronger(b, a) {
		out, other = b, a
	}
	if classRank[other.Class] > classRank[out.Class] {
		out.Class = other.Class
	}
	if impactRank(other.Impact) > impactRank(out.Impact) {
		out.Impact = other.Impact
	}
	out.InFixDiff = out.InFixDiff || other.InFixDiff
	if out.RuleQuote == "" {
		out.RuleQuote = other.RuleQuote
	}
	return out
}

// impactRank ranks an impact: one that blocks and queues a task, one that only blocks, none.
func impactRank(i model.BlockerImpact) int {
	switch {
	case i.Valid():
		return 2
	case i.Blocks():
		return 1
	}
	return 0
}

// classRank orders the classes by how much they hold a PR back; a class not listed ranks lowest.
var classRank = map[model.BlockerClass]int{model.BlockerFollowUp: 1, model.BlockerOwnerDecision: 2,
	model.BlockerDescription: 3, model.BlockerMustFix: 4, model.BlockerCritical: 5}

// stronger reports whether a holds the PR back more than b: fanind's own, then open, then the higher class.
func stronger(a, b model.Blocker) bool {
	switch {
	case a.Fanind != b.Fanind:
		return a.Fanind
	case a.Open() != b.Open():
		return a.Open()
	}
	return classRank[a.Class] > classRank[b.Class]
}

// ReviewerID is the ledger ID of a reviewer's entry with OwnPrefix ID id: ReviewerPrefix and the first
// reviewerHashLen hex digits of id's SHA-256, stable for id and short enough for the blocker schema.
func ReviewerID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return ReviewerPrefix + hex.EncodeToString(sum[:])[:reviewerHashLen]
}

// reviewerHashLen is the number of hex digits of a ReviewerID.
const reviewerHashLen = 12

// refresh is known blocker b after a review reported r of its ID: fanind's raise replaces it unless the owner accepted
// fanind's own; otherwise it takes status, evidence and head unless the owner accepted it.
func refresh(b, r model.Blocker) model.Blocker {
	switch {
	case r.Fanind && (!b.Fanind || b.Status != model.BlockerAccepted):
		r.Round = b.Round
		return r
	case b.Status != model.BlockerAccepted:
		b.Status, b.Evidence, b.Head = r.Status, r.Evidence, r.Head
	}
	return b
}

// OwnPrefix leads the ID of every blocker fanind raises itself, such as model.BlockerDecisionSpec.
const OwnPrefix = "fanind-"

// ReviewerPrefix leads the ledger ID of a reviewer's entry whose ID has OwnPrefix although fanind never raised it.
const ReviewerPrefix = "review-"

// Own reports whether b has fanind's ID: in a ledger, fanind raised it itself (see Apply).
func Own(b model.Blocker) bool { return strings.HasPrefix(b.ID, OwnPrefix) }

// Pinned reports whether b is never demoted, split off or downgraded: a critical blocker or one fanind raised
// itself. Only a fixed head or the owner's acceptance ends it.
func Pinned(b model.Blocker) bool { return b.Class == model.BlockerCritical || Own(b) }

// admitted reports whether a late blocker passes the owner's rule on late findings.
func admitted(b model.Blocker) bool {
	return b.InFixDiff || Pinned(b) || b.RuleQuote != ""
}

func openBlocking(l []model.Blocker) int {
	n := 0
	for _, b := range l {
		if b.Open() && b.Class.Blocking() {
			n++
		}
	}
	return n
}
