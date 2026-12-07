package wire

import "time"

// Worker is one agent on a host. Kind is "managed" for a fanin worker and "owner" for an owner session.
type Worker struct {
	Agent   string `json:"agent"`
	Project string `json:"project"`
	Session string `json:"session"`
	Status  string `json:"status"`
	Kind    string `json:"kind"`
	TaskID  string `json:"task_id,omitempty"`
	// WaitingOwner is set while the agent waits on the owner.
	WaitingOwner bool `json:"waiting_owner"`
}

// The worker kinds.
const (
	WorkerManaged = "managed"
	WorkerOwner   = "owner"
)

// Host is one machine, its agents and its load (SCENARIOS UI-9, UI-24). A non-empty Warning means the host could not
// be read; Workers is then empty, the load stays and Reachable is false. Label is the machine's own name (the hostname
// behind local), Local marks the daemon's host and Observe a host that is shown only, never a placement target.
type Host struct {
	Name    string   `json:"name"`
	Label   string   `json:"label,omitempty"`
	Warning string   `json:"warning,omitempty"`
	Workers []Worker `json:"workers"`
	Local   bool     `json:"local"`
	Observe bool     `json:"observe"`
	// Capacity sums max_parallel of the projects on the host; Used counts the unfinished runs that live there.
	Capacity  int        `json:"capacity"`
	Used      int        `json:"used"`
	Projects  []string   `json:"projects"`
	Reachable bool       `json:"reachable"`
	LastSeen  *time.Time `json:"last_seen,omitempty"`
}
