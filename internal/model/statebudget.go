package model

// EventBudgetExceeded records that a task sat in one budget phase past its project's budgets.state limit without
// progress; its attrs name the phase, the budget and since when the phase ran (SCENARIOS WD-28).
const EventBudgetExceeded EventType = "budget_exceeded"

// BudgetPhase is the part of a task's state that a progress budget bounds (SCENARIOS WD-28).
type BudgetPhase string

// The budget phases; a state outside them, and a gating task that waits for the go, has no budget.
const (
	// PhaseReported is a running task whose latest run reported and that has not reached the gate.
	PhaseReported BudgetPhase = "reported"
	// PhaseGateRead is a gating task without a gate verdict of this gating stay and without a CI wait.
	PhaseGateRead BudgetPhase = "gate_read"
	// PhaseReviewStart is a gating task whose verdict misses only the review, with no review run in flight.
	PhaseReviewStart BudgetPhase = "review_start"
	// PhaseCIPending is a gating task whose gate waits on pending checks.
	PhaseCIPending BudgetPhase = "ci_pending"
	// PhaseCIBacklog is a gating task whose head's pending check runs all wait for a runner (SCENARIOS WD-33).
	PhaseCIBacklog BudgetPhase = "ci_backlog"
	// PhaseQueuedBlocked is a queued task that waits on its after tasks, the active PR limit or the parked ceiling.
	PhaseQueuedBlocked BudgetPhase = "queued_blocked"
	// PhaseOwnerWait is a needs_owner or paused task whose cause is not transient; it gets a reminder, no question.
	PhaseOwnerWait BudgetPhase = "owner_wait"
)

// AllBudgetPhases lists every BudgetPhase.
var AllBudgetPhases = []BudgetPhase{PhaseReported, PhaseGateRead, PhaseReviewStart, PhaseCIPending, PhaseCIBacklog,
	PhaseQueuedBlocked, PhaseOwnerWait}

// BudgetHold is why a state budget does not count now (SCENARIOS WD-34 to WD-36).
type BudgetHold string

// The budget holds.
const (
	// BudgetHeldDrain is a next step a drain refuses.
	BudgetHeldDrain BudgetHold = "drain"
	// BudgetHeldVerify is a fanin_verify of the reported run in flight.
	BudgetHeldVerify BudgetHold = "verify"
	// BudgetHeldSlot is a red PR whose fix round waits for a worker slot.
	BudgetHeldSlot BudgetHold = "slot"
)

// AllBudgetHolds lists every BudgetHold.
var AllBudgetHolds = []BudgetHold{BudgetHeldDrain, BudgetHeldVerify, BudgetHeldSlot}

// The attrs of a budget_exceeded event.
const (
	// AttrBudgetPhase is the BudgetPhase that ran over.
	AttrBudgetPhase = "phase"
	// AttrBudgetSeconds is the phase's budget in seconds.
	AttrBudgetSeconds = "budget_s"
	// AttrBudgetSince is when the phase began or last made progress, RFC 3339 in UTC.
	AttrBudgetSince = "since"
)

// QuestionBudget asks the owner once about a task that ran over a state budget; the answer only acknowledges it,
// the recommended command is in its option (SCENARIOS WD-28).
const QuestionBudget QuestionKind = "budget"
