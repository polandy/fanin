package model

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidDecision is a worker decision the owner could not review: no question, bad options or a bad choice.
var ErrInvalidDecision = errors.New("model: invalid decision")

// DecisionState is where a worker decision stands in the owner's review.
type DecisionState string

// The decision states (SCENARIOS OA-40..OA-44).
const (
	DecisionOpen       DecisionState = "open"
	DecisionConfirmed  DecisionState = "confirmed"
	DecisionOverturned DecisionState = "overturned"
)

// AllDecisionStates lists every DecisionState.
var AllDecisionStates = []DecisionState{DecisionOpen, DecisionConfirmed, DecisionOverturned}

// ParseDecisionState reads a stored decision state; an unknown value is ErrUnknownValue.
func ParseDecisionState(s string) (DecisionState, error) {
	return parse("decision state", s, AllDecisionStates)
}

// Decision is a routine question a worker decided itself through fanin_decide; the owner reviews it afterwards.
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
	FollowUp   TaskID
	DecidedAt  time.Time
	ResolvedAt time.Time
}

// Validate checks the question, 2..MaxOptions distinct options, the chosen index and the reason.
func (d Decision) Validate() error {
	q := OwnerQuestion{Kind: QuestionTool, Question: d.Question, Options: d.Options, Recommended: d.Chosen}
	if err := q.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidDecision, err)
	}
	if strings.TrimSpace(d.Why) == "" {
		return fmt.Errorf("%w: empty why; give a one-line reason for the chosen option", ErrInvalidDecision)
	}
	return nil
}
