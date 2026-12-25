package wire

// Waiting is the reason one queued task waits (SCENARIOS UI-R15).
type Waiting struct {
	// Kind is active_pr, parked_ceiling, project_paused, hold, slots_busy, predecessor, owner_question, fix_lane, duplicate, model_quota, host or host_full.
	Kind string `json:"kind"`
	// WaitKind is "planned" (ends by itself) or "stuck" (nothing drives it) (SCENARIOS BR-9).
	WaitKind string `json:"wait_kind"`
	// Short is the line of a row; Text is the full sentence of the detail.
	Short string `json:"short"`
	Text  string `json:"text"`
	// Root is the task a chain member finally waits for; empty for the other kinds.
	Root string `json:"root,omitempty"`
}
