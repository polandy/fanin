package model

// Attr keys of a gate_verdict and a run_state event.
const (
	// AttrGate is the forge kind that read the PR of a gate_verdict, or GateNone; it marks the attrs-first shape.
	AttrGate = "gate"
	// AttrRepo is the repo of the PR of a gate_verdict.
	AttrRepo = "repo"
	// AttrRed is the JSON list of failed checks of a red gate_verdict.
	AttrRed = "red"
	// AttrCause is the red-cause key of a gate_verdict, or the normalized cause of a task_state into an env_broken pause (BR-14).
	AttrCause = "cause"
	// AttrRepeat marks the gate_verdict that decided a repeated red check; its value is AttrTrue.
	AttrRepeat = "repeat"
	// AttrBaseConflict marks a gate_verdict whose PR conflicts with its base (SCENARIOS CF-7); its value is AttrTrue.
	AttrBaseConflict = "base_conflict"
	// AttrReviewer is the review context that passed a gate_verdict.
	AttrReviewer = "reviewer"
	// AttrDescription is the fingerprint of the PR title and body a red CI gate_verdict was read with (SCENARIOS GH-111).
	AttrDescription = "description"
	// AttrRunFrom is the state a run_state event moves its run from.
	AttrRunFrom = "from_state"
)
