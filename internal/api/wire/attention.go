package wire

import (
	"time"

	"github.com/polandy/fanin/internal/model"
)

// The stages of Task.Stage, in pipeline order.
const (
	StageBacklog = string(model.TaskBacklog)
	StageQueued  = string(model.TaskQueued)
	StageOwner   = "owner"
	StageRunning = string(model.TaskRunning)
	StageGating  = string(model.TaskGating)
	StageMerging = "merging"
	StageDone    = string(model.TaskDone)
)

// The kinds of Attention.Kind. The first four wait for the owner (Attention.Owner), the rest are stuck.
const (
	AttentionQuestion = "question"
	AttentionGo       = "go"
	AttentionFailed   = string(model.TaskFailed)
	AttentionDeadWait = "dead_wait"
	AttentionPaused   = string(model.TaskPaused)
	AttentionAsks     = "asks"
	// AttentionCIRed is a red gate whose checks failed.
	AttentionCIRed = "ci_red"
	// AttentionReviewOpen is a red gate whose review is missing or not ready.
	AttentionReviewOpen = "review_open"
	// AttentionConflict is a red gate whose PR does not merge cleanly.
	AttentionConflict = "conflict"
	// AttentionGateRed is a red gate with none of those causes (a timeout, an unposted check, a closed PR).
	AttentionGateRed = "gate_red"
	AttentionHeld    = "held"
	// AttentionUndriven is an open task nothing drives; the owner confirms its repair (SCENARIOS WD-30).
	AttentionUndriven = "undriven"
	// AttentionConfirm is a go or cancel of the task that waits for the owner's confirmation (SCENARIOS UI-37).
	AttentionConfirm = "confirm"
)

// Attention is why a task needs the owner (Owner) or is stuck without them (SCENARIOS UI-R13).
type Attention struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	// Owner is set when the owner has an action; a stuck task without one waits for something else.
	Owner bool `json:"owner"`
	// Dead names the dependencies of a dead_wait that will not finish.
	Dead []string `json:"dead,omitempty"`
	// Repair is the repair an undriven task's owner confirms with fanin task repair.
	Repair string `json:"repair,omitempty"`
}

// Undriven is the open undriven episode of a task (SCENARIOS WD-30).
type Undriven struct {
	Since  time.Time `json:"since"`
	Repair string    `json:"repair"`
	Detail string    `json:"detail"`
}

// Stack is the relation of a task whose branch builds on the open PR of another task (SCENARIOS CH-89).
type Stack struct {
	// On is the predecessor, PR its pull request.
	On string `json:"on"`
	PR int    `json:"pr"`
	// Synced is the predecessor head the branch holds, Behind is true once the predecessor moved past it.
	Synced string `json:"synced"`
	Behind bool   `json:"behind"`
	// Text says it in one phrase.
	Text string `json:"text"`
}

// MergedTask is a task done today.
type MergedTask struct {
	ID       string    `json:"id"`
	Project  string    `json:"project"`
	Title    string    `json:"title"`
	MergedAt time.Time `json:"merged_at"`
}
