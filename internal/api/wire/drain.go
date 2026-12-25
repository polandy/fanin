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

// ModelLimit is a model quota that waits for its usage limit to lift (SCENARIOS GH-69).
type ModelLimit struct {
	Kind  string    `json:"kind"`
	Until time.Time `json:"until"`
}

// Drain is fanind's drain state.
type Drain struct {
	Draining bool `json:"draining"`
	// Stage is verify_hold while the drain only holds new verify runs, draining in the full drain; absent otherwise.
	Stage string `json:"stage,omitempty"`
	// Verifying are the runs whose fanin_verify runs in fanind, sorted.
	Verifying []string `json:"verifying"`
	// Deploy is the deploy drain that holds now; absent when none does (SCENARIOS DP-19).
	Deploy *DeployDrain `json:"deploy,omitempty"`
}

// DeployDrain is a drain of `fanin deploy drain --for`: from Since to Until fanind starts no worker and answers or
// resumes nothing by itself.
type DeployDrain struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
}
