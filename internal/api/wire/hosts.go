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

// WorkerUnknown is the Status of a live run whose host is not up: nobody can read it (SCENARIOS RH-31).
const WorkerUnknown = "unknown"

// Host is one machine, its agents and its load (SCENARIOS UI-9, UI-24). A non-empty Warning means the host could not
// be read; Workers is then empty but for the live runs of a probed host that is not up, the load stays and Reachable is false. Label is the machine's own name (the hostname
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
	// State is the probed health of a remote worker host: up, tunnel_down, unreachable or version_mismatch; empty for a
	// host fanind does not probe. StateCause says why it is not up, StateNote what an up host differs in and StateSince
	// when State last changed (SCENARIOS RH-30, RH-42).
	State      string     `json:"state,omitempty"`
	StateCause string     `json:"state_cause,omitempty"`
	StateNote  string     `json:"state_note,omitempty"`
	StateSince *time.Time `json:"state_since,omitempty"`
}
