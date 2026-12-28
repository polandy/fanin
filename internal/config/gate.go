package config

import (
	"fmt"
	"strings"
)

// Hook is a project's hook block with the schema defaults applied.
type Hook struct {
	// Retry runs a hook a restart cut off once more with attempt 2; false keeps the unknown-state hold (RP-26).
	Retry bool `yaml:"retry"`
}

// Intake is a project's intake block with the schema defaults applied.
type Intake struct {
	// MinTextChars is the shortest task text that draws no warning; 0 turns the length check off.
	MinTextChars int `yaml:"min_text_chars"`
	// Strict refuses a task with findings even when the caller accepts them.
	Strict bool `yaml:"strict"`
	// WeakMaxPaths is the most production paths a task of a weak worker kind may name (SCENARIOS MC-19).
	WeakMaxPaths int `yaml:"weak_max_paths"`
}

// Merge bounds the project's merge lock (SCENARIOS MG-2, MG-3) and sets when a green PR merges (MG-12).
type Merge struct {
	LockWait  Duration `yaml:"lock_wait"`
	LockLease Duration `yaml:"lock_lease"`
	// Policy is MergePolicyAuto or MergePolicyGo.
	Policy string `yaml:"policy"`
	// RetryAttempts bounds the retries of an expired pre-go or merge lease and of a store error in the merge (MG-22).
	RetryAttempts int `yaml:"retry_attempts"`
	// ConflictRuns bounds the fresh runs fanind starts for a merge the forge refuses as not mergeable; then the owner is asked.
	ConflictRuns int `yaml:"conflict_runs"`
	// MovedRounds bounds the consecutive merges the forge refuses for a moved head; the last one asks the owner (MG-36).
	MovedRounds int `yaml:"moved_rounds"`
	// AutoPaths are the globs a PR's changed files must all match to merge without the go under MergePolicyGo.
	AutoPaths []string `yaml:"auto_paths,omitempty"`
	// Trailers are "Key: Value" lines that end every squash commit body fanind writes (MG-6).
	Trailers []string `yaml:"trailers,omitempty"`
	// ReleaseBranches are head-branch globs of release PRs besides release-please's; they wait for the go (MG-13).
	ReleaseBranches []string `yaml:"release_branches,omitempty"`
	// ReleaseFreeze is ReleaseFreezeOff or ReleaseFreezeAuto: auto holds every other merge from the go on a release PR
	// until it is merged or closed (MG-31).
	ReleaseFreeze string `yaml:"release_freeze"`
	// HeadOnlyChecks are check names that judge only the head commit, so only the next merge can turn them green; a
	// base red on these alone holds no merge (MG-8).
	HeadOnlyChecks []string `yaml:"head_only_checks,omitempty"`
}

// Gate holds the wait limits of the gate per forge kind.
type Gate struct {
	GitHub GitHubGate `yaml:"github"`
	Gitea  GiteaGate  `yaml:"gitea"`
	// RequiredChecks are the check names every PR head must post; one that never starts ends the gate RED (GH-22).
	RequiredChecks []string `yaml:"required_checks,omitempty"`
	// FullChecks are the costly checks quick green leaves out and a merge needs as success; none by default (GH-118).
	FullChecks []string `yaml:"full_checks,omitempty"`
	// ReviewParallel starts the review of a head with its gate turn instead of after green CI (GH-44).
	ReviewParallel bool `yaml:"review_parallel"`
	// OwnerPathsFile is the repo file, read from the base branch, listing the paths whose change needs the owner's go
	// (QL-16).
	OwnerPathsFile string `yaml:"owner_paths_file,omitempty"`
	// GuardCheck is the guard check's mode, model and timeout; nothing reads it yet.
	GuardCheck GuardCheck `yaml:"guard_check,omitempty"`
	// NetworkOutage bounds how long the gate waits out a forge network outage before it asks the owner (GH-57).
	NetworkOutage Duration `yaml:"network_outage"`
	// RateLimitResets is how many forge rate-limit resets in a row the gate waits out before it asks the owner (GH-94).
	RateLimitResets int `yaml:"rate_limit_resets"`
}

// GitHubGate are the pending-check limits of a GitHub gate (GH-7).
type GitHubGate struct {
	WatchTimeout Duration `yaml:"watch_timeout"`
	Settle       Duration `yaml:"settle"`
	// AdvisoryWait bounds how long a pending check outside RequiredChecks holds the gate.
	AdvisoryWait Duration `yaml:"advisory_wait"`
	// RequiredWait bounds how long a required check absent on the head holds the gate before it never started.
	RequiredWait Duration `yaml:"required_wait"`
	MaxWaits     int      `yaml:"max_waits"`
	// StatusURL is the forge's public Statuspage components endpoint a forge CI outage polls (GH-56).
	StatusURL string `yaml:"status_url"`
	// StatusComponent is the component of StatusURL that says whether CI runs.
	StatusComponent string `yaml:"status_component"`
	// StatusInterval is how often a forge CI outage polls StatusURL.
	StatusInterval Duration `yaml:"status_interval"`
	// CancelRejectedCI stops the CI runs of a head whose review sent the worker back (GH-121).
	CancelRejectedCI bool `yaml:"cancel_rejected_ci"`
}

// GiteaGate are the poll limits of a Gitea gate (GT-4).
type GiteaGate struct {
	PollInterval   Duration `yaml:"poll_interval"`
	NociAfterPolls int      `yaml:"noci_after_polls"`
	MaxPolls       int      `yaml:"max_polls"`
}

// Lessons is a project's checklist of recent red causes (SCENARIOS RC-2, RC-3).
type Lessons struct {
	// Window is how far back the red gate verdicts are counted.
	Window Duration `yaml:"window"`
	// Max is the most causes the checklist names; 0 turns it off.
	Max int `yaml:"max"`
	// MemoryChars is the budget of the project's lessons memory in characters; 0 turns the memory off (RC-11).
	MemoryChars int `yaml:"memory_chars"`
	// Lines are the project's own rule per cause key, in place of the shipped line.
	Lines map[string]string `yaml:"lines,omitempty"`
}

// ruleFullChecks is the rule of a gate.full_checks entry the gate can never read as green (SCENARIOS GH-118).
const ruleFullChecks = "full-checks"

// faninStatusPrefix leads the commit statuses fanin posts itself.
const faninStatusPrefix = "fanin/"

// checkFullChecks refuses gate.full_checks on a forge whose gate does not read it, and fanin's own statuses in it.
func (c Config) checkFullChecks(path string, p Project) error {
	const ptr = "/gate/full_checks"
	if len(p.Gate.FullChecks) == 0 {
		return nil
	}
	if kind := c.Forges[p.Forge].Kind; kind != ForgeGitHub {
		return refErr(path, ptr, strings.Join(p.Gate.FullChecks, ", "), ruleFullChecks,
			fmt.Sprintf("set on a %s forge, and only the GitHub gate reads it", kind), "drop the key or set it to []")
	}
	for i, n := range p.Gate.FullChecks {
		if strings.HasPrefix(n, faninStatusPrefix) {
			return refErr(path, pointer(ptr, fmt.Sprint(i)), n, ruleFullChecks, "a status fanin posts itself, not a CI check",
				"list the names of the project's costly CI checks")
		}
	}
	return nil
}
