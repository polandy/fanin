package model

// The run_state detail prefixes of a run's errors; the store keeps the newest of them for the handover.
const (
	DetailStalled     = "stalled: "
	DetailSpawnFailed = "spawn failed "
	DetailTimeout     = "worker timeout: no heartbeat or result for "
	DetailRolledOver  = "rolled over: "
	DetailNudgeFailed = "nudge to "
)

// RunErrorDetails lists every run error prefix.
var RunErrorDetails = []string{DetailStalled, DetailSpawnFailed, DetailTimeout, DetailRolledOver, DetailNudgeFailed}

// VerifyProgressPrefix starts the progress note verify sends before each step and with the outcome; equals verify.ProgressPrefix.
const VerifyProgressPrefix = "verify: "

// VerifyOutcome is the outcome a verify progress note ends in; equals faninmcp.Outcome.
type VerifyOutcome string

// The verify outcomes the store folds into a task's failed step.
const (
	VerifyOutcomePass    VerifyOutcome = "pass"
	VerifyOutcomeFail    VerifyOutcome = "fail"
	VerifyOutcomeTimeout VerifyOutcome = "timeout"
	VerifyOutcomeBusy    VerifyOutcome = "busy"
)

// VerifyOutcomes lists every VerifyOutcome.
var VerifyOutcomes = []VerifyOutcome{VerifyOutcomePass, VerifyOutcomeFail, VerifyOutcomeTimeout, VerifyOutcomeBusy}

// The reconciled detail prefixes of a decision on a late result (SCENARIOS WD-10); the run id and result kind follow.
const (
	ReconcileLateAdopted    = "late result adopted: "
	ReconcileLateSuperseded = "late result superseded by a newer result, dropped: "
	ReconcileLateKept       = "late result kept, not adopted: "
	ReconcileLateAsked      = "late result of a reported run, owner asked: "
)

// LateReconcileDetails lists every late result decision prefix; the store keeps the newest decision per run.
var LateReconcileDetails = []string{ReconcileLateAdopted, ReconcileLateSuperseded, ReconcileLateKept, ReconcileLateAsked}
