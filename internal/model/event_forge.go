package model

const (
	// EventForgeHoldStarted records the start of the account-wide hold on forge calls after a rate limit; its detail
	// names the reset (SCENARIOS GH-95).
	EventForgeHoldStarted EventType = "forge_hold_started"
	// EventForgeHoldLifted records the end of that hold (SCENARIOS GH-95).
	EventForgeHoldLifted EventType = "forge_hold_lifted"
)
