package wire

import "time"

// Lease is one daemon-owned activity in flight under a store lease.
type Lease struct {
	Project string `json:"project"`
	TaskID  string `json:"task_id"`
	// Kind is gate_read, review, pre_go, pick, plan or merge (the merge and its post-merge hook).
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject,omitempty"`
	TakenAt   time.Time `json:"taken_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ForgeLimit is a forge account that waits for its rate limit to lift.
type ForgeLimit struct {
	Forge string    `json:"forge"`
	Until time.Time `json:"until"`
}

// Drain is fanind's drain state.
type Drain struct {
	Draining bool `json:"draining"`
	// Verifying are the runs whose fanin_verify runs in fanind, sorted.
	Verifying []string `json:"verifying"`
}
