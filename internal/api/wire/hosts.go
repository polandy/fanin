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
	// Load is the keeper's view of the host; nil while placement.load is off (SCENARIOS UI-38).
	Load *HostLoad `json:"load,omitempty"`
	// Idle is set while the host has had free places with work waiting for 15 minutes, in every placement.load mode
	// (SCENARIOS LD-22).
	Idle *HostIdle `json:"idle,omitempty"`
}

// HostIdle is a host with free places while work waits there, and the one cause that holds the most of it back.
type HostIdle struct {
	// Since is when free places and waiting work began.
	Since   time.Time `json:"since"`
	Free    int       `json:"free"`
	Waiting int       `json:"waiting"`
	// Kind is the wait kind of the cause, ready when nothing holds its tasks; Task its root task, absent without one;
	// Project the root's project when it is another one, else that of the cause's first waiting task.
	Kind     string `json:"kind"`
	Task     string `json:"task,omitempty"`
	Project  string `json:"project,omitempty"`
	Sentence string `json:"sentence"`
}

// HostLoad is what fanind's keeper says of a worker host. State, Sentence, the numbers and the held tasks are its words;
// a client prints them and judges nothing (SCENARIOS UI-38).
type HostLoad struct {
	// State is room, full or unknown; Mode is observe or enforce.
	State string `json:"state"`
	Mode  string `json:"mode"`
	// Measure decided State; Sentence says it with its value and limit.
	Measure  string `json:"measure,omitempty"`
	Sentence string `json:"sentence"`
	// The numbers, each with its limit; one the reading lacks is nil. Workers is live workers against max_workers.
	LoadPerCore          *LoadNumber `json:"load_per_core,omitempty"`
	MemoryAvailableBytes *LoadNumber `json:"memory_available_bytes,omitempty"`
	MemoryAvailablePct   *LoadNumber `json:"memory_available_percent,omitempty"`
	DiskFreeBytes        *LoadNumber `json:"disk_free_bytes,omitempty"`
	Workers              LoadNumber  `json:"workers"`
	// ReadingAgeSeconds is the age of the last reading; Settling counts the starts still charged.
	ReadingAgeSeconds *float64 `json:"reading_age_seconds,omitempty"`
	Settling          int      `json:"settling"`
	// HeldTasks are the ids the host holds (in observe mode, would hold) since HeldSince.
	HeldTasks []string   `json:"held_tasks"`
	HeldSince *time.Time `json:"held_since,omitempty"`
}

// LoadNumber is a measure and the limit it is judged by.
type LoadNumber struct {
	Value float64 `json:"value"`
	Limit float64 `json:"limit"`
}
