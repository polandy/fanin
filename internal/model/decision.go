package model

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidDecision is a worker decision the owner could not review: no question, bad options or a bad choice.
var ErrInvalidDecision = errors.New("model: invalid decision")

// DecisionState is where a worker decision stands: pending until its PR merges, then confirmed, or void.
type DecisionState string

// The decision states (SCENARIOS OA-40..OA-44, OA-96..OA-98).
const (
	// DecisionOpen is the legacy state of a decision waiting for the owner's review; Open confirms each one.
	DecisionOpen DecisionState = "open"
	// DecisionPending is a decision of a task whose PR has not merged yet.
	DecisionPending    DecisionState = "pending"
	DecisionConfirmed  DecisionState = "confirmed"
	DecisionOverturned DecisionState = "overturned"
	// DecisionVoid is a decision of a task that ended without a merge.
	DecisionVoid DecisionState = "void"
)

// AllDecisionStates lists every DecisionState.
var AllDecisionStates = []DecisionState{DecisionOpen, DecisionPending, DecisionConfirmed, DecisionOverturned,
	DecisionVoid}

// Who resolved a decision besides the owner (Decision.ResolvedBy).
const (
	// ResolvedByMerge is the merge of the task's PR (SCENARIOS OA-96).
	ResolvedByMerge = "merge"
	// ResolvedByEnd is the end of the task without a merge (SCENARIOS OA-97).
	ResolvedByEnd = "task_end"
	// ResolvedByMigration is the confirm of a legacy open decision at store open (SCENARIOS OA-98).
	ResolvedByMigration = "migration"
)

// ParseDecisionState reads a stored decision state; an unknown value is ErrUnknownValue.
func ParseDecisionState(s string) (DecisionState, error) {
	return parse("decision state", s, AllDecisionStates)
}

// Decision is a routine question a worker decided itself through fanin_decide; the merge of its PR confirms it.
type Decision struct {
	ID      string
	TaskID  TaskID
	RunID   RunID
	Project string
	// Question stands on its own, like an owner question.
	Question string
	Options  []Option
	// Chosen is the index into Options of the option the worker took.
	Chosen int
	// Why is the worker's one-line reason.
	Why string
	// Important flags a decision the owner reviews first: scope, spec, rework, API or no clear recommendation.
	Important bool
	// DecidedBy is who took the decision: empty for the worker, ActorFanind for fanind (SCENARIOS SC-4).
	DecidedBy string
	State     DecisionState
	// Text is the owner's correction of an overturned decision.
	Text string
	// FollowUp is the task an overturn queued; empty when the correction went to the running worker.
	FollowUp TaskID
	// ResolvedBy is what resolved it: ResolvedByMerge, ResolvedByEnd, ResolvedByMigration, or empty for the owner.
	ResolvedBy string
	// PR is the merged PR that confirmed it; 0 for none.
	PR int
	// SpecPath and SpecAnchor name the spec file and section that state the decision; empty when not recorded.
	SpecPath, SpecAnchor string
	// SpecMissing is derived on read, never stored: the review blocks the task's PR until the decision is in the spec.
	SpecMissing bool
	DecidedAt   time.Time
	ResolvedAt  time.Time
}

// Validate checks the question, 2..MaxOptions distinct options, the chosen index and the reason.
func (d Decision) Validate() error {
	q := OwnerQuestion{Kind: QuestionTool, Cause: StopOther, Question: d.Question, Options: d.Options, Recommended: d.Chosen}
	if err := q.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidDecision, err)
	}
	if strings.TrimSpace(d.Why) == "" {
		return fmt.Errorf("%w: empty why; give a one-line reason for the chosen option", ErrInvalidDecision)
	}
	return nil
}
