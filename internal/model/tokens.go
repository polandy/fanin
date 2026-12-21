package model

// Phase says which part of the work a token reading belongs to (SCENARIOS OB-6).
type Phase string

// The phases of token accounting: a worker run's three, then the headless calls.
const (
	PhaseImplementation Phase = "implementation"
	PhaseFix            Phase = "fix"
	PhaseNudge          Phase = "nudge"
	PhasePick           Phase = "pick"
	PhasePlan           Phase = "plan"
	PhaseReview         Phase = "review"
)

// worker reports whether the phase books tokens of the run's own worker.
func (p Phase) worker() bool { return p == PhaseImplementation || p == PhaseFix || p == PhaseNudge }

// Billing weights per thousand tokens, relative to one uncached input token (1000).
const (
	weightInput         = 1000
	weightCacheCreation = 1250
	weightCacheRead     = 100
	weightOutput        = 5000
	weightScale         = 1000
)

// TokenCount is the tokens of a call or a group of calls, cached input kept apart from uncached.
type TokenCount struct {
	Input         int64
	CacheCreation int64
	CacheRead     int64
	Output        int64
}

// Total is every token.
func (c TokenCount) Total() int64 { return c.Input + c.CacheCreation + c.CacheRead + c.Output }

// Billable is the billing-weighted figure in uncached-input tokens: cache creation 1.25, cache read 0.1, output 5.
func (c TokenCount) Billable() int64 {
	return (c.Input*weightInput + c.CacheCreation*weightCacheCreation + c.CacheRead*weightCacheRead +
		c.Output*weightOutput) / weightScale
}

// Add returns the sum of c and o.
func (c TokenCount) Add(o TokenCount) TokenCount {
	return TokenCount{Input: c.Input + o.Input, CacheCreation: c.CacheCreation + o.CacheCreation,
		CacheRead: c.CacheRead + o.CacheRead, Output: c.Output + o.Output}
}

// TokenUsage is one ledger entry: what a call, or a worker's phase, cost. Missing counts the readings that
// should have come with it and did not; a missing reading is never booked as zero tokens.
type TokenUsage struct {
	Project string
	TaskID  TaskID
	RunID   RunID
	// Shape and Model default to the task's when empty.
	Shape Shape
	Model string
	Phase Phase
	// Label names the call or phase: "pick", "fix-1", "nudge-review"; it never carries the call's text.
	Label string
	TokenCount
	Missing int
	// ModelCalls and LateCalls count transcript calls; Subagent marks the subagents' tokens (SCENARIOS OB-8).
	ModelCalls int64
	LateCalls  int64
	Subagent   bool
}

// TokenTotal is the sum of the ledger entries of one project, task shape, model and phase.
type TokenTotal struct {
	Project string
	Shape   Shape
	Model   string
	Phase   Phase
	// Calls counts the ledger entries, Missing the readings that never came.
	Calls   int
	Missing int
	// ModelCalls and LateCalls count transcript model calls (SCENARIOS OB-8); Subagent is the subagents' tokens.
	ModelCalls int64
	LateCalls  int64
	Subagent   int64
	// USDEq sums the entries' list-price equivalent; nil when any entry has no price (SCENARIOS OB-13).
	USDEq *float64
	TokenCount
}
