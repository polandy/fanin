package model

import (
	"encoding/json"
	"slices"
)

// BlockerClass says what a blocker of a review asks for (SCENARIOS OC-23).
type BlockerClass string

// The blocker classes.
const (
	// BlockerMustFix is a defect the worker fixes before the PR merges.
	BlockerMustFix BlockerClass = "must-fix"
	// BlockerFollowUp is a real defect outside this PR: with a valid impact it becomes a queued task, and it never
	// blocks the merge.
	BlockerFollowUp BlockerClass = "follow-up"
	// BlockerOwnerDecision needs the owner: it parks the PR with one question.
	BlockerOwnerDecision BlockerClass = "owner-decision"
	// BlockerCritical is a security, data loss or access control defect.
	BlockerCritical BlockerClass = "critical"
	// BlockerDescription rests only on the PR title or body: the worker edits it, the owner is not asked.
	BlockerDescription BlockerClass = "description"
)

// AllBlockerClasses lists every BlockerClass.
var AllBlockerClasses = []BlockerClass{BlockerMustFix, BlockerFollowUp, BlockerOwnerDecision, BlockerCritical,
	BlockerDescription}

// Blocking reports whether an open blocker of class c keeps the PR from merging through a worker fix: the open
// must-fix, critical and description blockers are the set the progress budget counts.
func (c BlockerClass) Blocking() bool {
	return c == BlockerMustFix || c == BlockerCritical || c == BlockerDescription
}

// BlockerImpact is the kind of the blocking rule (prompt.BlockingRule, SCENARIOS OC-73) a defect is.
type BlockerImpact string

// The impacts.
const (
	ImpactWrongBehaviour BlockerImpact = "wrong-behaviour"
	ImpactDataLoss       BlockerImpact = "data-loss"
	ImpactSecurity       BlockerImpact = "security"
	// ImpactWeakenedGuard is a guard, check, CI rule or test weakened without the owner's approval.
	ImpactWeakenedGuard BlockerImpact = "weakened-guard"
	// ImpactUntestedBehaviour is changed behaviour without a test that fails without the change.
	ImpactUntestedBehaviour BlockerImpact = "untested-behaviour"
	// ImpactWrongUserDocs is user documentation that is wrong after the change.
	ImpactWrongUserDocs BlockerImpact = "wrong-user-docs"
)

// AllBlockingImpacts lists the impacts that make a finding block.
var AllBlockingImpacts = []BlockerImpact{ImpactWrongBehaviour, ImpactDataLoss, ImpactSecurity, ImpactWeakenedGuard,
	ImpactUntestedBehaviour, ImpactWrongUserDocs}

// Blocks reports whether i is one of AllBlockingImpacts.
func (i BlockerImpact) Blocks() bool { return slices.Contains(AllBlockingImpacts, i) }

// AllBlockerImpacts lists the impacts with which a follow-up queues a task (SCENARIOS OC-28).
var AllBlockerImpacts = []BlockerImpact{ImpactWrongBehaviour, ImpactDataLoss, ImpactSecurity}

// Valid reports whether i is one of AllBlockerImpacts.
func (i BlockerImpact) Valid() bool { return slices.Contains(AllBlockerImpacts, i) }

// UnmarshalJSON reads any JSON value and never fails: one that is no string is no impact.
func (i *BlockerImpact) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		s = ""
	}
	*i = BlockerImpact(s)
	return nil
}

// BlockerDecisionSpec is the ID of the must-fix blocker fanind raises for a decision missing from the spec.
const BlockerDecisionSpec = "fanind-decision-spec"

// BlockerStatus is whether a blocker still stands.
type BlockerStatus string

// The blocker statuses.
const (
	BlockerOpen BlockerStatus = "open"
	BlockerDone BlockerStatus = "done"
	// BlockerAccepted is a blocker the owner accepted as it is; no review reopens it (SCENARIOS OC-50).
	BlockerAccepted BlockerStatus = "accepted"
	// BlockerMinor downgrades a blocker without a kind in the answer to a correction note; the review drops the entry
	// after its check, so no ledger holds it (SCENARIOS OC-73).
	BlockerMinor BlockerStatus = "minor"
)

// The option labels of a blocker question (SCENARIOS OC-29, OC-50).
const (
	BlockerFix    = "Fix it in this PR"
	BlockerAccept = "Accept as it is"
)

// AllBlockerStatuses lists the statuses a review reports; only the owner sets BlockerAccepted.
var AllBlockerStatuses = []BlockerStatus{BlockerOpen, BlockerDone}

// Blocker is one entry of a PR's blocker ledger; its JSON form is the element of a review's blocker block.
type Blocker struct {
	// ID is stable across the rounds of one PR.
	ID    string       `json:"id"`
	Class BlockerClass `json:"class"`
	// Impact is the kind of the blocking rule, as the reviewer gave it; empty on a ledger stored without the field.
	Impact BlockerImpact `json:"impact,omitempty"`
	// Summary is one line on what is wrong.
	Summary string `json:"summary"`
	// Evidence is a file:line, a quoted project rule or a concrete failure.
	Evidence string `json:"evidence"`
	// Acceptance says when the blocker counts as done.
	Acceptance string        `json:"acceptance"`
	Status     BlockerStatus `json:"status"`
	// InFixDiff says a blocker first raised after round 1 lies in the diff of the fix.
	InFixDiff bool `json:"in_fix_diff,omitempty"`
	// RuleQuote is the written project rule a blocker first raised after round 1 quotes.
	RuleQuote string `json:"rule_quote,omitempty"`
	// Head is the PR head the evidence was given on; fanind sets it, empty on a legacy ledger.
	Head string `json:"head,omitempty"`
	// Round is the review round that raised the blocker; the ledger sets it.
	Round int `json:"-"`
}

// Open reports whether the blocker still stands.
func (b Blocker) Open() bool { return b.Status == BlockerOpen }

// BlockerProgress is the review budget state of one PR.
type BlockerProgress struct {
	// Rounds counts the review rounds posted on the PR.
	Rounds int
	// Stalled counts the consecutive rounds whose open blocking set did not shrink.
	Stalled int
}
