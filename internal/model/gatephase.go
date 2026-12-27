package model

import (
	"slices"
	"time"
)

// EventGatePhase records that the gate phase of a gating task changed; a read that keeps the phase appends none
// (SCENARIOS GH-86).
const EventGatePhase EventType = "gate_phase"

// AttrGatePhase is the GatePhase a gate_phase event names.
const AttrGatePhase = "gate_phase"

// GatePhase is what a gating task waits on, one of a fixed precedence; the task state stays gating (SCENARIOS GH-85).
type GatePhase string

// The gate phases, highest precedence first.
const (
	GatePhaseUndriven   GatePhase = "undriven"
	GatePhaseGo         GatePhase = "waits_go"
	GatePhaseUnreadable GatePhase = "unreadable"
	GatePhaseFixing     GatePhase = "being_fixed"
	GatePhaseCatchUp    GatePhase = "catching_up"
	GatePhaseCI         GatePhase = "ci_runs"
	GatePhaseReview     GatePhase = "review_runs"
	GatePhaseHeld       GatePhase = "held"
	GatePhaseTurn       GatePhase = "merge_turn"
	GatePhaseMerging    GatePhase = "merging"
)

// AllGatePhases lists every GatePhase in precedence order.
var AllGatePhases = []GatePhase{GatePhaseUndriven, GatePhaseGo, GatePhaseUnreadable, GatePhaseFixing, GatePhaseCatchUp,
	GatePhaseCI, GatePhaseReview, GatePhaseHeld, GatePhaseTurn, GatePhaseMerging}

// GateBase is the condition "up to date with the base branch".
type GateBase string

// The base conditions.
const (
	GateBaseUpToDate GateBase = "up_to_date"
	GateBaseBehind   GateBase = "behind"
	GateBaseConflict GateBase = "conflict"
	GateBaseUnknown  GateBase = "unknown"
)

// AllGateBases lists every GateBase.
var AllGateBases = []GateBase{GateBaseUpToDate, GateBaseBehind, GateBaseConflict, GateBaseUnknown}

// GateCI is the condition of the head's CI checks.
type GateCI string

// The CI conditions.
const (
	GateCIRunning GateCI = "running"
	GateCIGreen   GateCI = "green"
	GateCIRed     GateCI = "red"
	GateCINone    GateCI = "none"
	GateCIUnknown GateCI = "unknown"
)

// AllGateCIs lists every GateCI.
var AllGateCIs = []GateCI{GateCIRunning, GateCIGreen, GateCIRed, GateCINone, GateCIUnknown}

// GateReview is the condition of the head's fanin review.
type GateReview string

// The review conditions; adopted is a ready status posted without a review run of this head.
const (
	GateReviewRuns     GateReview = "runs"
	GateReviewReady    GateReview = "ready"
	GateReviewAdopted  GateReview = "adopted"
	GateReviewNotReady GateReview = "not_ready"
	GateReviewNone     GateReview = "none"
	GateReviewUnknown  GateReview = "unknown"
)

// AllGateReviews lists every GateReview.
var AllGateReviews = []GateReview{GateReviewRuns, GateReviewReady, GateReviewAdopted, GateReviewNotReady,
	GateReviewNone, GateReviewUnknown}

// GateTurn is the condition of the task's merge turn.
type GateTurn string

// The merge turn conditions; none is a task not in line yet.
const (
	GateTurnNone    GateTurn = "none"
	GateTurnQueued  GateTurn = "queued"
	GateTurnNext    GateTurn = "next"
	GateTurnMerging GateTurn = "merging"
)

// AllGateTurns lists every GateTurn.
var AllGateTurns = []GateTurn{GateTurnNone, GateTurnQueued, GateTurnNext, GateTurnMerging}

// GateReading is what the scheduler's last gate read of a task saw (SCENARIOS GH-84).
type GateReading struct {
	Head string `json:"head,omitempty"`
	// BaseBranch is the branch the PR aims at.
	BaseBranch string `json:"base_branch,omitempty"`
	// Unreadable marks a read that failed; Error is its cause and every condition is unknown.
	Unreadable bool     `json:"unreadable,omitempty"`
	Error      string   `json:"error,omitempty"`
	Base       GateBase `json:"base"`
	// Behind counts the base commits the head lacks; 0 when not known.
	Behind int    `json:"behind,omitempty"`
	CI     GateCI `json:"ci"`
	// Green and Total count the head's checks; Open names the ones still running or not posted, Failed the red ones.
	Green  int      `json:"green,omitempty"`
	Total  int      `json:"total,omitempty"`
	Open   []string `json:"open,omitempty"`
	Failed []string `json:"failed,omitempty"`
	// FullMissing names the full checks without a success; the other fields leave them out unless they failed (GH-120).
	FullMissing []string `json:"full_missing,omitempty"`
	// Queued counts the open check runs that wait for a runner, Running the open checks that run (SCENARIOS WD-33).
	Queued  int `json:"queued,omitempty"`
	Running int `json:"running,omitempty"`
	// QueuedSince is when the head's checks began to wait for runners with none running; zero without a backlog.
	QueuedSince time.Time `json:"queued_since,omitzero"`
	// CIStarted is when the oldest open check started; zero when not known.
	CIStarted time.Time  `json:"ci_started,omitzero"`
	Review    GateReview `json:"review"`
}

// Backlog reports whether r is a runner backlog: open check runs wait for a runner and none runs (SCENARIOS WD-33).
func (r GateReading) Backlog() bool {
	return !r.Unreadable && r.CI == GateCIRunning && r.Queued > 0 && r.Running == 0
}

// SameAs reports whether r and o say the same; CIStarted and QueuedSince are left out, the ages of a read move them.
func (r GateReading) SameAs(o GateReading) bool {
	return r.Head == o.Head && r.BaseBranch == o.BaseBranch && r.Unreadable == o.Unreadable && r.Error == o.Error &&
		r.Base == o.Base && r.Behind == o.Behind && r.CI == o.CI && r.Green == o.Green && r.Total == o.Total &&
		r.Queued == o.Queued && r.Running == o.Running &&
		slices.Equal(r.Open, o.Open) && slices.Equal(r.Failed, o.Failed) &&
		slices.Equal(r.FullMissing, o.FullMissing) && r.Review == o.Review
}

// GateRecord is the stored gate reading of a task with the phase it gives and since when that phase holds.
type GateRecord struct {
	TaskID  TaskID
	Phase   GatePhase
	Since   time.Time
	ReadAt  time.Time
	Reading GateReading
}

func init() {
	attrSchema[EventGatePhase] = map[string]attrSpec{AttrGatePhase: valueSet(AllGatePhases), AttrHead: {}}
}
