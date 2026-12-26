// Package config loads and validates the fanin config directory (spec: docs/dev/spec/config.md).
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/polandy/fanin/internal/model"
)

// The config sentinels.
var (
	// ErrRead is returned when the config directory or one of its files cannot be read.
	ErrRead = errors.New("config: unreadable")
	// ErrInvalid is returned for a config that breaks the schema or a rule beyond it.
	ErrInvalid = errors.New("config: invalid")
	// ErrUnknownProject is returned for a project name no project file defines.
	ErrUnknownProject = errors.New("config: unknown project")
	// ErrModel is returned when no model, or one the worker kind does not take, results for a worker.
	ErrModel = errors.New("config: bad model")
)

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

// Config is the loaded config directory.
type Config struct {
	// Dir is the absolute config directory.
	Dir string
	// Listen is the host:port of the HTTP API.
	Listen string
	// Store is the SQLite file, absolute after Load.
	Store string
	Log   Log
	// OwnerTokenEnv and QueueTokenEnv name the variables of the owner token and the queue token (empty: none).
	OwnerTokenEnv, QueueTokenEnv string
	// OwnerConfirmTokenEnv names the variable of the confirm token, which approves a go or cancel (empty: none, so
	// go and cancel answer 500); it differs from the owner and queue token variables.
	OwnerConfirmTokenEnv string
	// Notify is the push channel for owner notes.
	Notify Notify
	// Redaction is the operator part of the filter on text posted to a forge.
	Redaction    Redaction
	Models       Models            // Models holds the aliases of the ledger's model names.
	Prices       []Price           // Prices are the dated list prices; none means no USD-eq.
	Subscription []SubscriptionFee // Subscription is the dated monthly fee; none means no paid figure.
	Stats        Stats             // Stats are the targets and the regression rule of the stats API.
	Metrics      Metrics           // Metrics switches the Prometheus endpoint; it is off by default.
	// Hosts are the remote hosts of hosts.yaml by name; local is not among them.
	Hosts map[string]Host
	// LocalLabels are the stated labels of this host.
	LocalLabels []string
	// LocalMaxWorkers is the worker limit of this host, 0 when unset; MaxWorkersOn has the default.
	LocalMaxWorkers int
	// Placement says what the load of a host does to a start.
	Placement Placement
	// Forges are the forges of forges.yaml by name.
	Forges map[string]Forge
	// WorkerKinds are the kinds of worker-kinds.yaml by name.
	WorkerKinds map[string]WorkerKind
	// Picker selects the kind and model of the picker run.
	Picker Picker
	// Projects are the project files with defaults applied, sorted by name.
	Projects []Project
	// Triggers are the intake sources of triggers.yaml.
	Triggers Triggers
	// DefaultAutoAnswer is the moved auto_answer under defaults, for the one-time take-over (AU-22).
	DefaultAutoAnswer *MovedKey `yaml:"-"`
	// TrustedProxy lets an authenticating reverse proxy stand in for the owner token; nil leaves it off.
	TrustedProxy *TrustedProxy
	OIDC         *OIDC // browser sign-in through an identity provider; nil leaves it off
	// DrainTimeout bounds how long a stop waits for daemon-owned activities before it cuts them.
	DrainTimeout       Duration
	TelemetryRetention Duration // how long telemetry rows stay before the daily pass sums them (OB-17)
	EventRetention     Duration // how long a finished task's events stay before the daily pass prunes them; 0 is off (OB-38)
	ArchiveAfter       Duration // how long a finished task stays live before the daily pass archives it; 0 is off (OB-40)
	// EventRate is the alarm on a runaway event writer (SCENARIOS OB-25).
	EventRate EventRate
	// ForgeCalls limits the GitHub calls of the process (SCENARIOS GH-96 to GH-99).
	ForgeCalls ForgeCalls
	// StoreBudget is the alarm on a growing database (SCENARIOS OB-28).
	StoreBudget StoreBudget
	// API bounds the SSE streams and waits (SCENARIOS AC-10, AC-11).
	API API
	// SelfDeploy triggers the deploy of fanind's own project after a merge; nil leaves it off (DP-8).
	SelfDeploy *SelfDeploy
	// lines maps each file (relative to Dir) to the line of every key in it, for the effective config.
	lines map[string]map[string]int
}

// Log selects the log format and level.
type Log struct {
	Format string `yaml:"format"`
	Level  string `yaml:"level"`
}

// Notify selects the push channel; SignalNumber and WebhookURL (it may hold credentials) are never logged, and
// WebhookHeaderEnv and NtfyTokenEnv name the variables that hold the header value and the ntfy access token.
type Notify struct {
	Kind         string `yaml:"kind"`
	UIURL        string `yaml:"ui_url,omitempty"`
	Prefix       string `yaml:"prefix,omitempty"`
	SignalNumber string `yaml:"signal_number,omitempty"`
	SignalCLI    string `yaml:"signal_cli,omitempty"`

	WebhookURL       string `yaml:"webhook_url,omitempty"`
	WebhookBody      string `yaml:"webhook_body,omitempty"`
	WebhookHeader    string `yaml:"webhook_header,omitempty"`
	WebhookHeaderEnv string `yaml:"webhook_header_env,omitempty"`

	NtfyURL      string `yaml:"ntfy_url,omitempty"`
	NtfyTopic    string `yaml:"ntfy_topic,omitempty"`
	NtfyTokenEnv string `yaml:"ntfy_token_env,omitempty"`
}

// Redaction adds to the built-in filter of forge posts (SCENARIOS FG-1): Hosts become <host>, Patterns replace Match.
type Redaction struct {
	Hosts    []string           `yaml:"hosts,omitempty"`
	Patterns []RedactionPattern `yaml:"patterns,omitempty"`
}

// RedactionPattern is one regular expression and its replacement ($1 style references work).
type RedactionPattern struct {
	Match   string `yaml:"match"`
	Replace string `yaml:"replace"`
}

// Picker is the worker kind and model of the picker run.
type Picker struct {
	Kind  string `yaml:"kind"`
	Model string `yaml:"model"`
}

// Project is one project file with the daemon and schema defaults applied.
type Project struct {
	Name string `yaml:"-"`
	Path string `yaml:"path"`
	// Host is the home, the first of Hosts; Load fills both from whichever key the file has.
	Host  string   `yaml:"host"`
	Hosts []string `yaml:"hosts,omitempty"`
	// HostPaths give a listed host another clone or worktree dir; Path and WorktreeDir are those of this host, and
	// of the host OnHost bound.
	HostPaths map[string]HostDirs `yaml:"host_paths,omitempty"`
	// Own are the file's own path and worktree_dir, set where HostPaths is.
	Own HostDirs `yaml:"-"`
	// Needs are the labels every task needs of a host; NeedsRules add some by task label.
	Needs      []string    `yaml:"needs,omitempty"`
	NeedsRules []NeedsRule `yaml:"needs_rules,omitempty"`
	// HostCheck is the shell command fanin doctor runs on each host to prove the project's toolchain.
	HostCheck string `yaml:"host_check,omitempty"`
	// Rank orders the projects that wait for one host's free slot (LD-18).
	Rank     model.ProjectRank `yaml:"rank"`
	Forge    string            `yaml:"forge"`
	Base     string            `yaml:"base"`
	Fallback string            `yaml:"fallback,omitempty"`
	// QuotaFallback are the kinds and models a run may move to when its own runway is too short, in order (QD-6).
	QuotaFallback []QuotaCandidate `yaml:"quota_fallback,omitempty"`
	WorkerKind    string           `yaml:"worker_kind"`
	WorkerRuntime string           `yaml:"worker_runtime"`
	Model         string           `yaml:"model,omitempty"`
	// WorkerModel is the model of every task without an explicit model, fanind's own fix tasks included; it wins over model_rules (MC-8).
	WorkerModel string `yaml:"worker_model,omitempty"`
	ReviewSkill string `yaml:"review_skill"`
	ReviewModel string `yaml:"review_model"`
	ReviewKind  string `yaml:"review_kind"`
	// Arbiter is how far a stuck review's arbiter reaches, recommend or decide; ArbiterModel is its model (OC-31).
	Arbiter       string   `yaml:"arbiter"`
	ArbiterModel  string   `yaml:"arbiter_model"`
	ReviewTimeout Duration `yaml:"review_timeout"`
	MaxParallel   int      `yaml:"max_parallel"`
	// MaxActivePRs and MaxParkedPRs limit the unmerged PRs that run or wait on a trigger (CH-8); FixLaneSlots caps its fix lane (CH-19); FixLintLines caps the lint findings of a fix nudge (GH-71); ReturnSlots are the slots past max_parallel only gate returns use (CH-54).
	MaxActivePRs int `yaml:"max_active_prs"`
	MaxParkedPRs int `yaml:"max_parked_prs"`
	FixLaneSlots int `yaml:"fix_lane_slots"`
	ReturnSlots  int `yaml:"return_slots"`
	// Serial runs one task at a time through its merge: an open PR or live run holds the project (CH-58).
	Serial bool `yaml:"serial"`
	// SerialParallel is off, disjoint, lanes or optimistic: a serial project's task whose allowed_paths overlap no
	// holder's takes a further slot, up to max_parallel holders (CH-60); under lanes one task per lane holds it (CH-64);
	// under optimistic any task takes a further slot (CH-91).
	SerialParallel string `yaml:"serial_parallel"`
	// Lanes are the lanes of serial_parallel lanes; the lane without paths is the default lane (CH-64, CH-67).
	Lanes        []Lane `yaml:"lanes,omitempty"`
	FixLintLines int    `yaml:"fix_lint_lines"`
	// SharedRedMinPRs is how many open PRs red on one cause open a branches ci hold with one fix; 0 is off (FX-3).
	SharedRedMinPRs int      `yaml:"shared_red_min_prs"`
	Budgets         Budgets  `yaml:"budgets"`
	Merge           Merge    `yaml:"merge"`
	Intake          Intake   `yaml:"intake"` // thin-task checks of owner intake (SCENARIOS IN-14, IN-15)
	StallAfter      Duration `yaml:"stall_after"`
	WorkerTimeout   Duration `yaml:"worker_timeout"`
	WorkerMaxWall   Duration `yaml:"worker_max_wall"`
	// UnknownStatusLimit is how long a worker status may stay unknown before the owner is asked (SCENARIOS WD-11).
	UnknownStatusLimit Duration `yaml:"unknown_status_limit"`
	// LoopStallAfter is how long a project with ready tasks and no worker may see no event before the owner is asked
	// (SCENARIOS WD-13); zero turns the watchdog off.
	LoopStallAfter Duration `yaml:"loop_stall_after"`
	// ScopeMode says whether a task's allowed_paths are a fence or a hint (SCENARIOS SC-57).
	ScopeMode ScopeMode `yaml:"scope_mode"`
	// ScopeAutoWiden lets fanind add plain files outside a task's allowed_paths on its own (SCENARIOS SC-4, SC-5).
	ScopeAutoWiden bool `yaml:"scope_auto_widen"`
	// DefaultAllowedPaths is the allowed_paths of an owner task queued without --allow (SCENARIOS IN-22, IN-23).
	DefaultAllowedPaths []string `yaml:"default_allowed_paths,omitempty"`
	// ScopeSharedPaths are exact files any task may tighten without owning them (SCENARIOS SC-34, SC-35).
	ScopeSharedPaths []string `yaml:"scope_shared_paths,omitempty"`
	// ScopeCompanions let fanind widen onto a file another started task holds (SCENARIOS SC-37).
	ScopeCompanions []ScopeCompanion `yaml:"scope_companions,omitempty"`
	// AutoAnswer is a moved key: the policy is an owner setting and only the one-time take-over reads it (AU-22).
	AutoAnswer *MovedKey `yaml:"auto_answer,omitempty"`
	// AutoAnswerGrace is how long a routine stuck question waits before fanind answers it (OA-23).
	AutoAnswerGrace Duration `yaml:"auto_answer_grace"`
	Gate            Gate     `yaml:"gate"`
	OCMerge         string   `yaml:"oc_merge"`
	Loop            string   `yaml:"loop"`
	PostMergeHook   string   `yaml:"post_merge_hook,omitempty"`
	// StopRequiresBase is always or overlap: whether the stop hook refuses a branch behind the base only when the PR
	// overlaps the base's changes or conflicts (SCENARIOS GD-9).
	StopRequiresBase string `yaml:"stop_requires_base"`
	// PostMergeFail is hold_merges or stop_all (SCENARIOS MG-9).
	PostMergeFail string `yaml:"post_merge_fail"`
	// PostMergeHookTimeout kills a hook past it; the hook then counts as failed (SCENARIOS MG-10).
	PostMergeHookTimeout Duration `yaml:"post_merge_hook_timeout"`
	// Hook is the post-merge hook's contract block (SCENARIOS MG-21, RP-26).
	Hook       Hook   `yaml:"hook"`
	PreGoCheck string `yaml:"pre_go_check,omitempty"`
	// PreGoCheckHost is the ssh destination that runs the pre_go_check instead of this host (SCENARIOS GT-13).
	PreGoCheckHost string `yaml:"pre_go_check_host,omitempty"`
	// PreGoCheckTimeout kills a pre_go_check past it; zero means the default of 30m (GT-13).
	PreGoCheckTimeout Duration `yaml:"pre_go_check_timeout,omitempty"`
	// Verify is the fast tier the fanin_verify tool runs in a run's worktree (SCENARIOS AW-17).
	Verify []VerifyStep `yaml:"verify,omitempty"`
	// VerifyTimeout bounds each verify step and a heavy step's wait for the host lease (AW-18, AW-19).
	VerifyTimeout Duration `yaml:"verify_timeout"`
	// PushVerifyTimeout bounds the push guard hook, which runs the whole verify tier before a worker's git push (GD-1).
	PushVerifyTimeout Duration `yaml:"push_verify_timeout"`
	// VerifyRun is the opt-in fresh verify run per PR head; nil means the project has none (SCENARIOS VF-1).
	VerifyRun *VerifyRun `yaml:"verify_run,omitempty"`
	// Explore is the opt-in scheduled exploration run; nil means the project has none (SCENARIOS EX-1).
	Explore *Explore `yaml:"explore,omitempty"`
	// FormalVerify is the formal verification run's block; a project key only, never under defaults (FV-2).
	FormalVerify FormalVerify `yaml:"formal_verify"`
	// Quality is the project's quality ladder block; nil means the project has none (SCENARIOS QL-1).
	Quality *Quality `yaml:"quality,omitempty"`
	// TodoFile is the checklist the picker reads, relative to the checkout; empty means TODO.md (SCENARIOS PK-9).
	TodoFile string `yaml:"todo_file,omitempty"`
	// WorktreeDir holds the runs' worktrees; empty means the checkout's parent (SCENARIOS SP-12).
	WorktreeDir string `yaml:"worktree_dir,omitempty"`
	// Roles names the model of the picker, worker and reviewer role; an empty one keeps today's choice (RL-1).
	Roles Roles `yaml:"roles,omitempty"`
	// ModelRules choose the worker model per task by fixed rules (MC-1).
	ModelRules ModelRules `yaml:"model_rules,omitempty"`
	// Lessons is the checklist of recent red causes in the worker prompt and the fix nudge (RC-2).
	Lessons Lessons `yaml:"lessons"`
	Learn   Learn   `yaml:"learn"` // Learn queues a learn task for a red cause that recurs (LR-1).
	// Instructions and InstructionsFile are the standing rules of every worker prompt; at most one is set (WI-1).
	Instructions     string `yaml:"instructions,omitempty"`
	InstructionsFile string `yaml:"instructions_file,omitempty"`
	// PRTitlePattern is a regexp the PR title must match and CommitTrailers are the trailer keys the PR's commits must
	// carry; fanind nudges the worker before the gate when either fails (SCENARIOS PH-9, PH-10).
	PRTitlePattern string   `yaml:"pr_title_pattern,omitempty"`
	CommitTrailers []string `yaml:"commit_trailers,omitempty"`
	// ReviewChecks is the extra evidence the review of each head gets (SCENARIOS OC-10).
	ReviewChecks []ReviewCheck `yaml:"review_checks,omitempty"`
	// ClashSeries are numbered series; ClashGapless those whose later PR waits, not a gap number (CH-31, CH-45).
	ClashSeries  []string `yaml:"clash_series,omitempty"`
	ClashGapless []string `yaml:"clash_gapless,omitempty"`
	// ReserveNumbers makes workers reserve the ClashSeries numbers through fanind; the gate checks them (CH-48).
	ReserveNumbers bool `yaml:"reserve_numbers,omitempty"`
	// SourcePaths are the app code, tests and helpers: a red test on a diff touching none gets a fix task (TR-11).
	SourcePaths []string `yaml:"source_paths,omitempty"`
	// ReviewSkipPaths are the low-risk path patterns whose PRs get no review run (SCENARIOS OC-17).
	ReviewSkipPaths []string `yaml:"review_skip_paths,omitempty"`
	// ReviewScreenshotHosts allow-lists the PR body's screenshot hosts; empty means the review's default (OC-51).
	ReviewScreenshotHosts []string `yaml:"review_screenshot_hosts,omitempty"`
	// ReviewScreenshotCheck names the CI check that fetches every image of the PR body; green on the head it proves them (OC-53).
	ReviewScreenshotCheck string `yaml:"review_screenshot_check,omitempty"`
	// Permissions is what fanind approves of a worker's permission prompts (SCENARIOS PM-1).
	Permissions Permissions `yaml:"permissions"`
	// Milestones turns on the project's increments; nil means the project has none (SCENARIOS MS-1).
	Milestones *Milestones `yaml:"milestones,omitempty"`
	// Color overrides the colour derived from the name; empty means derived (SCENARIOS UI-4, UI-5).
	Color string `yaml:"color,omitempty"`
}

// ReviewCheckRender is the review check kind that attaches a CI artifact's screenshots (SCENARIOS OC-10).
const ReviewCheckRender = "render"

// Load reads the config directory dir, validates every file against its embedded schema and the references
// between the files, and applies the defaults.
func Load(dir string) (Config, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Config{}, fmt.Errorf("%w: %s: %w; pass the config directory with --config", ErrRead, dir, err)
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return Config{}, fmt.Errorf("%w: %s is not a readable directory; pass the config directory with --config",
			ErrRead, dir)
	}
	t, err := readTree(abs)
	if err != nil {
		return Config{}, err
	}
	cfg, err := t.build()
	if err != nil {
		return Config{}, err
	}
	if err := t.checkRefs(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Project returns the project called name.
func (c Config) Project(name string) (Project, bool) {
	for _, p := range c.Projects {
		if p.Name == name {
			return p, true
		}
	}
	return Project{}, false
}
