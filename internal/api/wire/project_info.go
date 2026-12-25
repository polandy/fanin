package wire

import "time"

// ProjectInfo is what the config says about one project, with its pause flag and colour (SCENARIOS UI-6). When
// Error is set the config part is empty; Name, Paused and the derived colour are always there.
type ProjectInfo struct {
	Name       string `json:"name"`
	Host       string `json:"host,omitempty"`
	Forge      string `json:"forge,omitempty"`
	WorkerKind string `json:"worker_kind,omitempty"`
	// Models are the models the project's worker kind takes, in config order (SCENARIOS UI-R60).
	Models      []string `json:"models,omitempty"`
	Runtime     string   `json:"runtime,omitempty"`
	MaxParallel int      `json:"max_parallel"`
	// MaxActivePRs and MaxParkedPRs are the project's PR limits (SCENARIOS CH-8); 0 reads as the default.
	MaxActivePRs int `json:"max_active_prs,omitempty"`
	MaxParkedPRs int `json:"max_parked_prs,omitempty"`
	// ReturnSlots are the slots past MaxParallel that only gate returns use (SCENARIOS CH-54).
	ReturnSlots int `json:"return_slots,omitempty"`
	// FixLaneSlots is fix_lane_slots, the fix-lane tasks that run at once (SCENARIOS CH-19, FX-4); 0 reads as the default.
	FixLaneSlots int `json:"fix_lane_slots,omitempty"`
	// Serial is true for a project that runs one task at a time through its merge (SCENARIOS CH-58).
	Serial bool `json:"serial,omitempty"`
	// SerialParallel is serial_parallel, empty while off: disjoint, lanes or optimistic (SCENARIOS CH-60, CH-64, CH-91).
	SerialParallel string `json:"serial_parallel,omitempty"`
	// Lanes are the lane names of a serial_parallel lanes project in config order and DefaultLane the one without
	// paths (SCENARIOS CH-64).
	Lanes       []string `json:"lanes,omitempty"`
	DefaultLane string   `json:"default_lane,omitempty"`
	// SharedPaths are scope_shared_paths: no overlap of two tasks' allowed_paths (SCENARIOS SC-34).
	SharedPaths []string `json:"shared_paths,omitempty"`
	// SlotsUsed counts the runs that hold a slot of max_parallel; a gating task holds none (SCENARIOS CH-9).
	// ActivePRs and ParkedPRs count the open PRs by class, apart from the slots (SCENARIOS CH-12).
	SlotsUsed int `json:"slots_used"`
	// SlotsNote names why SlotsUsed is above MaxParallel; empty while it is not (SCENARIOS UI-R13).
	SlotsNote string `json:"slots_note,omitempty"`
	ActivePRs int    `json:"active_prs"`
	ParkedPRs int    `json:"parked_prs"`
	// Paused is true while a pause is requested or in force, until the project is resumed.
	Paused bool `json:"paused"`
	// PausedSince is when the pause was requested and ResumeAt when it ends by itself; both are absent while the
	// project is not paused, ResumeAt also for a pause without an end (SCENARIOS FP-16).
	PausedSince *time.Time `json:"paused_since,omitempty"`
	ResumeAt    *time.Time `json:"resume_at,omitempty"`
	// PauseSource is PauseSourceOwner or PauseSourceAuto (a breaker, hold or limit); absent while not paused.
	PauseSource string `json:"pause_source,omitempty"`
	// Rank is "top" for a top-ranked project and empty for a normal one (SCENARIOS UI-41).
	Rank string `json:"rank,omitempty"`
	// Color is the effective palette name; ColorSource says whether it is derived or an override.
	Color       string `json:"color"`
	ColorSource string `json:"color_source"`
	// StateBudgets maps a task state to the seconds the project allows it before the UI marks its age as over budget;
	// a state without an entry has no budget (SCENARIOS UI-R27).
	StateBudgets map[string]int64 `json:"state_budgets,omitempty"`
	// Error says why the project's config could not be read.
	Error string `json:"error,omitempty"`
	// WhyNothing is the one line why nothing starts: the project has ready tasks but no worker (SCENARIOS UI-R15).
	WhyNothing string `json:"why_nothing,omitempty"`
	// FixLane is the project's current fix lane task; absent while the lane is empty (SCENARIOS WD-27).
	FixLane *FixLane `json:"fix_lane,omitempty"`
}

// The serial_parallel values ProjectInfo carries (SCENARIOS CH-60, CH-64, CH-91).
const (
	SerialParallelDisjoint   = "disjoint"
	SerialParallelLanes      = "lanes"
	SerialParallelOptimistic = "optimistic"
)
