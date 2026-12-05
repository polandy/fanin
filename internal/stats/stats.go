// Package stats derives the per-task and per-run fact rows of the metrics layer from the event log and the token
// ledger (SCENARIOS SF-1 to SF-4). It reads no clock and no store: the same input gives the same rows.
package stats

import (
	"time"

	"github.com/polandy/fanin/internal/model"
)

// FactsVersion is the version of the derivation; a stored version below it makes the facts be rebuilt at start.
const FactsVersion = 3

// KindUnknown is the nudge kind of a legacy event whose detail the parser does not know.
const KindUnknown = "unknown"

// Outcome is how a task ended.
type Outcome string

// The outcomes; an open task has none.
const (
	OutcomeOpen     Outcome = ""
	OutcomeMerged   Outcome = "merged"
	OutcomeDone     Outcome = Outcome(model.TaskDone)
	OutcomeFailed   Outcome = Outcome(model.TaskFailed)
	OutcomeCanceled Outcome = Outcome(model.TaskCanceled)
)

// Input is everything Derive reads about one task.
type Input struct {
	Task model.TaskID
	// Events are the task's events in sequence order.
	Events []model.Event
	// Runs are the task's runs; they give the host and the final state, which no event carries.
	Runs []RunInfo
	// Ledger are the token_usage rows of the task, with and without a run.
	Ledger []LedgerRow
}

// RunInfo is the part of a run row the facts need.
type RunInfo struct {
	ID                 model.RunID
	Host               string
	State              model.RunState
	StartedAt, EndedAt time.Time
}

// LedgerRow is one token_usage row.
type LedgerRow struct {
	RunID model.RunID
	Phase model.Phase
	Model string
	Count model.TokenCount
	// USD is the list-price equivalent; nil when the model had no price.
	USD *float64
}

// TaskFacts is the derived row of one task.
type TaskFacts struct {
	TaskID  model.TaskID
	Project string
	// CreatedAt, FirstStartedAt, FirstGatingAt and FinishedAt are zero while unset.
	CreatedAt, FirstStartedAt, FirstGatingAt, FinishedAt time.Time
	Outcome                                              Outcome
	Runs                                                 int
	// Nudges counts worker_nudged events by kind.
	Nudges map[string]int
	// Reviews counts the reviews that gave a verdict of ready or not_ready.
	Reviews     int
	FirstReview model.ReviewVerdict
	// RealQuestions and ArtefactQuestions count the questions asked by class.
	RealQuestions, ArtefactQuestions int
	// OwnerWaitSeconds is the time real questions waited for an answer.
	OwnerWaitSeconds int64
	// RedGates counts gate_verdict events with verdict red.
	RedGates       int
	BillableTokens int64
	// NudgeTokens is the part of BillableTokens booked in the nudge phase.
	NudgeTokens int64
	// USDEq is the list-price equivalent of the ledger rows; nil when one of them is unpriced.
	USDEq     *float64
	ZeroTouch bool
	// Legacy is set when a row of the facts was read from free text.
	Legacy  bool
	Version int
}

// RunFacts is the derived row of one run.
type RunFacts struct {
	RunID                      model.RunID
	TaskID                     model.TaskID
	Project, Host, Model       string
	StartedAt, EndedAt         time.Time
	State                      model.RunState
	Implementation, Fix, Nudge int64
	BillableTokens             int64
	USDEq                      *float64
	Version                    int
}
