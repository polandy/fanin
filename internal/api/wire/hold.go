package wire

import "time"

// Hold is an active project hold.
type Hold struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Reason  string `json:"reason"`
	FixTask string `json:"fix_task"`
	// PR is the release PR a release hold waits for; 0 for the other kinds (SCENARIOS MG-31).
	PR int `json:"pr,omitempty"`
	// Scope is what lifts a ci hold: base or branches; PRs are the PRs a branches hold covers (SCENARIOS FX-2).
	Scope     string    `json:"scope"`
	PRs       []int     `json:"prs,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
