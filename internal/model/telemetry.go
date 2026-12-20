package model

import "time"

// TelemetryKind names one kind of high-frequency signal kept apart from the event log (SCENARIOS SQ-17).
type TelemetryKind string

// The telemetry kinds.
const (
	// TelemetryHeartbeat is a worker's fanin_progress call without a note.
	TelemetryHeartbeat TelemetryKind = "heartbeat"
	// TelemetryHookProgress is a tool-call heartbeat of the worker's agent hooks, at most one per report.HookEvery.
	TelemetryHookProgress TelemetryKind = "hook_progress"
	// TelemetryTokenUsage is the token reading of one headless call (pick, plan, review, arbiter).
	TelemetryTokenUsage TelemetryKind = "token_usage"
)

// AllTelemetryKinds lists every TelemetryKind.
var AllTelemetryKinds = []TelemetryKind{TelemetryHeartbeat, TelemetryHookProgress, TelemetryTokenUsage}

// LivenessKinds are the kinds that show a worker is alive (SCENARIOS OB-16).
var LivenessKinds = []TelemetryKind{TelemetryHeartbeat, TelemetryHookProgress}

// ParseTelemetryKind reads a stored telemetry kind; an unknown value is ErrUnknownValue.
func ParseTelemetryKind(s string) (TelemetryKind, error) {
	return parse("telemetry kind", s, AllTelemetryKinds)
}

// DefaultTelemetryRetention is how long telemetry rows stay before the retention pass rolls them into daily sums.
const DefaultTelemetryRetention = 14 * 24 * time.Hour

// Telemetry is one telemetry row. It is never an event: it wakes no scheduler step and reaches no SSE client.
type Telemetry struct {
	ID      int64
	At      time.Time
	Project string
	TaskID  TaskID
	RunID   RunID
	Kind    TelemetryKind
	// Usage is set on a token_usage row; it is the row's attrs.
	Usage *TelemetryUsage
}

// Beat is the liveness beats of one run and kind on one UTC day.
type Beat struct {
	RunID   RunID
	TaskID  TaskID
	Project string
	Kind    TelemetryKind
	// Day is the UTC date, YYYY-MM-DD.
	Day string
	// LastAt is the newest beat of the day.
	LastAt time.Time
	// Beats is how many beats the day counted.
	Beats int64
}

// TelemetryUsage is the attrs of a token_usage row.
type TelemetryUsage struct {
	Label         string `json:"label,omitempty"`
	Model         string `json:"model,omitempty"`
	Input         int64  `json:"input"`
	CacheCreation int64  `json:"cache_creation"`
	CacheRead     int64  `json:"cache_read"`
	Output        int64  `json:"output"`
	Missing       int64  `json:"missing"`
	// Detail is the summary line of a row the migration moved out of the event log; such a row has no counts.
	Detail string `json:"detail,omitempty"`
}

// Tokens returns u's counts as a TokenCount.
func (u TelemetryUsage) Tokens() TokenCount {
	return TokenCount{Input: u.Input, CacheCreation: u.CacheCreation, CacheRead: u.CacheRead, Output: u.Output}
}

// TelemetryDaily is one rolled-up day: heartbeats per run and kind, token usage per project and model.
type TelemetryDaily struct {
	// Day is the UTC date, YYYY-MM-DD.
	Day     string
	Kind    TelemetryKind
	Project string
	// RunID is set for the liveness kinds, empty for token_usage.
	RunID RunID
	// Model is set for token_usage, empty for the liveness kinds.
	Model string
	Count int64
	TokenCount
	Missing int64
}

// DefaultEventRetention is how long after a task finished its events stay before the retention pass prunes them
// (ADR-0025).
const DefaultEventRetention = 90 * 24 * time.Hour

// DefaultArchiveAfter is how long after a task finished it stays in the live store before the retention pass moves
// it to the archive directory (ADR-0022).
const DefaultArchiveAfter = 14 * 24 * time.Hour

// DaemonEventRetention is how long events without a task stay; the pass uses the shorter of it and event_retention.
const DaemonEventRetention = 30 * 24 * time.Hour
