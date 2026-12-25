// Package stats derives the per-task and per-run fact rows of the metrics layer from the event log and the token
// ledger (SCENARIOS SF-1 to SF-4). It reads no clock and no store: the same input gives the same rows.
package model

import (
	"time"
)

// FactsVersion is the version of the derivation; a stored version below it makes the facts be rebuilt at start.
const FactsVersion = 10

// LocalHost is the host a run stored without one counts on (SCENARIOS SF-85).
const LocalHost = "local"

// KindUnknown is the nudge kind of a legacy event whose detail the parser does not know.
const KindUnknown = "unknown"

// Outcome is how a task ended.
type Outcome string

// The outcomes; an open task has none.
const (
	OutcomeOpen     Outcome = ""
	OutcomeMerged   Outcome = "merged"
	OutcomeDone     Outcome = Outcome(TaskDone)
	OutcomeFailed   Outcome = Outcome(TaskFailed)
	OutcomeCanceled Outcome = Outcome(TaskCanceled)
)

// Input is everything Derive reads about one task.
type Input struct {
	Task TaskID
	// Events are the task's events in sequence order.
	Events []Event
	// Runs are the task's runs; they give the host and the final state, which no event carries.
	Runs []RunInfo
	// Ledger are the token_usage rows of the task, with and without a run.
	Ledger []LedgerRow
	// FixLane marks a fix-lane task, whose slot time is of class fix lane.
	FixLane bool
}

// SlotClass is why a run holds a slot (SCENARIOS SF-32).
type SlotClass string

// The slot classes.
const (
	// ClassFresh is a run's work up to its task's first gate return.
	ClassFresh SlotClass = "fresh"
	// ClassGateReturn is work after the task went from gating back to running.
	ClassGateReturn SlotClass = "gate_return"
	// ClassFixLane is any work of a fix-lane task.
	ClassFixLane SlotClass = "fix_lane"
)

// AllSlotClasses lists every SlotClass.
var AllSlotClasses = []SlotClass{ClassFresh, ClassGateReturn, ClassFixLane}

// SlotSpan is a time a run held a slot (HoldsSlot); a zero End means it still does.
type SlotSpan struct {
	Class      SlotClass
	Start, End time.Time
}

// RunInfo is the part of a run row the facts need.
type RunInfo struct {
	ID                 RunID
	Host               string
	State              RunState
	StartedAt, EndedAt time.Time
}

// LedgerRow is one token_usage row.
type LedgerRow struct {
	RunID RunID
	Phase Phase
	Model string
	Count TokenCount
	// Calls counts the transcript model calls behind Count; 0 when unknown.
	Calls int64
	// USD is the list-price equivalent; nil when the model had no price.
	USD *float64
}

// TaskFacts is the derived row of one task.
type TaskFacts struct {
	TaskID  TaskID
	Project string
	// CreatedAt, FirstStartedAt, FirstGatingAt and FinishedAt are zero while unset.
	CreatedAt, FirstStartedAt, FirstGatingAt, FinishedAt time.Time
	Outcome                                              Outcome
	Runs                                                 int
	// Nudges counts worker_nudged events by kind.
	Nudges map[string]int
	// Reviews counts the reviews that gave a verdict of ready or not_ready.
	Reviews     int
	FirstReview ReviewVerdict
	// RealQuestions and ArtefactQuestions count the questions asked by class.
	RealQuestions, ArtefactQuestions int
	// OwnerWaitSeconds is the time real questions waited for an answer.
	OwnerWaitSeconds int64
	// WorkingSeconds and GatingSeconds are the closed stints in running and gating; ReturnSlotWaitSeconds is the part
	// of gating in which a gate return waited for a slot, over SlotWaits waits.
	WorkingSeconds, GatingSeconds, ReturnSlotWaitSeconds int64
	SlotWaits                                            int
	// QueuedSeconds is creation to the first start; 0 before it.
	QueuedSeconds int64
	// QueuedByKind is the queued time by recorded wait kind; nil without any.
	QueuedByKind map[string]int64
	// PROpenedAt is the first done_pr report; PROpenSeconds runs from it to the merge, 0 unless both are set.
	PROpenedAt    time.Time
	PROpenSeconds int64
	// RedGates counts gate_verdict events with verdict red.
	RedGates       int
	BillableTokens int64
	// ModelTokens is BillableTokens by model over every run of the task, retries included; nil without a ledger row.
	ModelTokens map[string]int64
	// FixRounds counts the fix, review and conflict nudges (the budget's fix rounds).
	FixRounds int
	// DiffLines is the lines the merged PR changed; DiffLinesUnknown when the merge recorded none.
	DiffLines int64
	// NudgeTokens is the part of BillableTokens booked in the nudge phase.
	NudgeTokens int64
	// USDEq is the list-price equivalent of the ledger rows; nil when one of them is unpriced.
	USDEq     *float64
	ZeroTouch bool
	// OwnerTouches counts the touches by anyone but fanin (events within TouchWindow are one); OwnerSteers their steering
	// events, which no touch counts. TouchCauses, TouchKinds and TouchActors split the touches by cause key, kind and
	// actor kind; nil without.
	OwnerTouches, OwnerSteers int
	TouchCauses, TouchKinds   map[string]int
	TouchActors               map[string]int
	// Legacy is set when a row of the facts was read from free text.
	Legacy  bool
	Version int
	// RunShares (in start order) and Size are filled by the stats read, not stored; Size is empty without a task row.
	RunShares []RunShare
	Size      Size
}

// RunFacts is the derived row of one run.
type RunFacts struct {
	RunID                      RunID
	TaskID                     TaskID
	Project, Host, Model       string
	StartedAt, EndedAt         time.Time
	State                      RunState
	Implementation, Fix, Nudge int64
	BillableTokens             int64
	USDEq                      *float64
	// Spans are the times the run held a slot, in order.
	Spans   []SlotSpan
	Version int
}
