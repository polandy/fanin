package config

// Log formats.
const (
	LogJSON = "json"
	LogText = "text"
)

// Log levels.
const (
	LevelDebug = "debug"
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
)

// HostLocal is the built-in host name for the host fanind runs on.
const HostLocal = "local"

// Forge kinds.
const (
	ForgeGitHub = "github"
	ForgeGitea  = "gitea"
)

// Worker runtimes.
const (
	RuntimeHerdr    = "herdr"
	RuntimeHeadless = "headless"
)

// worker_runtime values: the terminal runtime of a project's interactive workers.
const (
	WorkerRuntimeHerdr = "herdr"
	WorkerRuntimeHC    = "hc"
)

// WorkerKindOpencode is the worker kind the opencode sandbox runs; its wrapper only wraps herdr.
const WorkerKindOpencode = "opencode"

// DefaultWorkerKind is the schema default of worker_kind; a task a weak project kind cannot take goes to it.
const DefaultWorkerKind = "claude"

// oc_merge values.
const (
	OCMergeAuto   = "auto"
	OCMergeManual = "manual"
)

// merge.policy values: auto merges a green PR, go leaves it ready for the owner's go (SCENARIOS MG-12).
const (
	MergePolicyAuto = "auto"
	MergePolicyGo   = "go"
)

// merge.release_freeze values: auto opens a release hold on the owner's go for a release PR (SCENARIOS MG-31).
const (
	ReleaseFreezeOff  = "off"
	ReleaseFreezeAuto = "auto"
)

// review_kind values: who reviews an opencode PR, the headless Claude review or the sandbox (SCENARIOS OC-11).
const (
	ReviewKindClaude   = "claude"
	ReviewKindOpencode = "opencode"
)

// post_merge_fail values: what a failed post-merge hook holds (SCENARIOS MG-4, MG-9).
const (
	PostMergeFailHoldMerges = "hold_merges"
	PostMergeFailStopAll    = "stop_all"
)

// stop_requires_base values: whether a run with an open PR may stop while behind the base (SCENARIOS GD-9).
const (
	StopRequiresBaseAlways  = "always"
	StopRequiresBaseOverlap = "overlap"
)

// loop values: who drives a project's workers.
const (
	LoopBash  = "bash"
	LoopFanin = "fanin"
)
