package wire

import "time"

// Deploy is the running commit next to the newest merged one.
type Deploy struct {
	Running  string `json:"running"`
	Merged   string `json:"merged,omitempty"`
	Deployed string `json:"deployed,omitempty"`
	// DeployedAt is when the last deploy finished; absent before the first recorded deploy (SCENARIOS DP-20).
	DeployedAt time.Time `json:"deployed_at,omitzero"`
	// Behind is true when the running commit is not the newest merged one.
	Behind bool `json:"behind"`
	// Pending are the merged tasks no deploy has built yet (SCENARIOS DP-16).
	Pending []PendingTask `json:"pending"`
	// Wait is what the deploy waits on now, when it waits (SCENARIOS DP-32); absent otherwise.
	Wait *DeployWait `json:"wait,omitempty"`
}

// DeployWait is a deploy_waiting event: the reason (merge, interval, ...), its detail and when it was recorded.
type DeployWait struct {
	Reason string    `json:"reason"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at"`
}

// PendingTask is a merged task that is not deployed yet, with its merge commit and its runs that are not over.
type PendingTask struct {
	Task string `json:"task"`
	// Title is the task's title, also of an archived task; empty when the task is not known.
	Title    string   `json:"title"`
	Commit   string   `json:"commit"`
	LiveRuns []string `json:"live_runs"`
}

// The CI states of DeployMain.CI.
const (
	CIGreen   = "green"
	CIRed     = "red"
	CIPending = "pending"
	CIUnknown = "unknown"
)

// DeployMain is the head of the self-deploy project's main branch next to the deployed commit (SCENARIOS DP-20).
type DeployMain struct {
	Project string `json:"project"`
	// Head is the main head commit and Title its headline.
	Head  string `json:"head"`
	Title string `json:"title,omitempty"`
	// CI is green, red, pending or unknown (no check reported); Failing names the failed checks of a red head.
	CI      string   `json:"ci"`
	Failing []string `json:"failing"`
	// Deployed is the commit the last deploy built; Behind is true when it is not the main head.
	Deployed string `json:"deployed,omitempty"`
	Behind   bool   `json:"behind"`
}
