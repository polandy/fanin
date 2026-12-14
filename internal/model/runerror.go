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
