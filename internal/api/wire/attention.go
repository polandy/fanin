package wire

import "time"

// The stages of Task.Stage, in pipeline order.
const (
	StageQueued  = "queued"
	StageOwner   = "owner"
	StageRunning = "running"
	StageGating  = "gating"
	StageMerging = "merging"
	StageDone    = "done"
)

// The kinds of Attention.Kind. The first four wait for the owner (Attention.Owner), the rest are stuck.
const (
	AttentionQuestion = "question"
	AttentionGo       = "go"
	AttentionFailed   = "failed"
	AttentionDeadWait = "dead_wait"
	AttentionPaused   = "paused"
	AttentionAsks     = "asks"
	AttentionCIRed    = "ci_red"
	AttentionStalled  = "stalled"
)

// Attention is why a task needs the owner (Owner) or is stuck without them (SCENARIOS UI-R13).
type Attention struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	// Owner is set when the owner has an action; a stuck task without one waits for something else.
	Owner bool `json:"owner"`
	// Dead names the dependencies of a dead_wait that will not finish.
	Dead []string `json:"dead,omitempty"`
}

// MergedTask is a task done today.
type MergedTask struct {
	ID       string    `json:"id"`
	Project  string    `json:"project"`
	Title    string    `json:"title"`
	MergedAt time.Time `json:"merged_at"`
}
