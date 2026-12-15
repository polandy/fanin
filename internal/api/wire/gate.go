package wire

import "time"

// Gate is what a gating task waits on, computed by the daemon only (SCENARIOS GH-84, docs/dev/spec/gate.md "Gate
// phase").
type Gate struct {
	// Phase is undriven, waits_go, unreadable, being_fixed, catching_up, ci_runs, review_runs, held, merge_turn or
	// merging, the first that holds in that order.
	Phase string `json:"phase"`
	// Word is the phase in plain words; Sentence says what the task waits for, with numbers.
	Word     string `json:"word"`
	Sentence string `json:"sentence"`
	// WaitsOn is owner, worker, fanin, forge, ci, review, hold or merge_turn.
	WaitsOn string `json:"waits_on"`
	// Since is when the phase began; zero when nothing says.
	Since time.Time `json:"since"`
	// Head is the PR head the last gate read saw; empty before the first read.
	Head   string     `json:"head"`
	Base   GateBase   `json:"base"`
	CI     GateCI     `json:"ci"`
	Review GateReview `json:"review"`
	Turn   GateTurn   `json:"turn"`
	// ETA is when CI is usually green; absent without history of the project's green CI times.
	ETA *time.Time `json:"eta,omitempty"`
}

// GateBase is the condition "up to date with the base branch": up_to_date, behind, conflict or unknown.
type GateBase struct {
	State string `json:"state"`
	// Behind counts the base commits the head lacks; 0 when not known.
	Behind int `json:"behind,omitempty"`
}

// GateCI is the condition of the head's checks: running, green, red, none or unknown.
type GateCI struct {
	State string `json:"state"`
	Green int    `json:"green"`
	Total int    `json:"total"`
	// Open names the checks still running or not posted; Failed the red ones.
	Open   []string `json:"open,omitempty"`
	Failed []string `json:"failed,omitempty"`
	// UsualMinutes is the median minutes of the project's green CI; absent without history.
	UsualMinutes int `json:"usual_minutes,omitempty"`
}

// GateReview is the condition of the head's fanin review: runs, ready, adopted, not_ready, none or unknown.
type GateReview struct {
	State string `json:"state"`
}

// GateTurn is the merge turn: none (not in line), queued (Position and Ahead set), next or merging.
type GateTurn struct {
	State    string `json:"state"`
	Position int    `json:"position,omitempty"`
	Ahead    string `json:"ahead,omitempty"`
}
