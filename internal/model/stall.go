package model

// StallReason says why a run moved to stalled.
type StallReason string

// The stall reasons.
const (
	// StallQuiet is a worker whose pane went quiet.
	StallQuiet StallReason = "quiet"
	// StallBGShell is a worker waiting on a background shell.
	StallBGShell StallReason = "bg_shell"
	// StallNoHeartbeat is a run the stall timer found without a heartbeat.
	StallNoHeartbeat StallReason = "no_heartbeat"
	// StallUnsentInput is a worker whose input box kept fanin's text unsent.
	StallUnsentInput StallReason = "unsent_input"
	// StallUnacknowledged is a worker that sent no beat after fanin's message and its re-send (SCENARIOS AW-62).
	StallUnacknowledged StallReason = "unacknowledged"
	// StallPasteBroken is a worker whose input box holds only part of fanin's text (SCENARIOS AW-63).
	StallPasteBroken StallReason = "paste_broken"
)

// AllStallReasons lists every StallReason.
var AllStallReasons = []StallReason{StallQuiet, StallBGShell, StallNoHeartbeat, StallUnsentInput, StallUnacknowledged,
	StallPasteBroken}
