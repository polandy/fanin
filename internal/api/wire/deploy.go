package wire

// Deploy is the running commit next to the newest merged one.
type Deploy struct {
	Running  string `json:"running"`
	Merged   string `json:"merged,omitempty"`
	Deployed string `json:"deployed,omitempty"`
	// Behind is true when the running commit is not the newest merged one.
	Behind bool `json:"behind"`
	// Pending are the merged tasks no deploy has built yet (SCENARIOS DP-16).
	Pending []PendingTask `json:"pending"`
}

// PendingTask is a merged task that is not deployed yet, with its merge commit and its runs that are not over.
type PendingTask struct {
	Task     string   `json:"task"`
	Commit   string   `json:"commit"`
	LiveRuns []string `json:"live_runs"`
}
