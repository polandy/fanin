package model

import "time"

// Verdict is a gate's answer for one PR head. An unreadable gate is an error, never a Verdict.
type Verdict string

// The gate verdicts.
const (
	VerdictGreen   Verdict = "green"
	VerdictPending Verdict = "pending"
	VerdictRed     Verdict = "red"
)

// AllVerdicts lists every Verdict.
var AllVerdicts = []Verdict{VerdictGreen, VerdictPending, VerdictRed}

// ParseVerdict reads a stored verdict; an unknown value is ErrUnknownValue.
func ParseVerdict(s string) (Verdict, error) { return parse("verdict", s, AllVerdicts) }

// HoldKind says what a project hold stops.
type HoldKind string

// The hold kinds.
const (
	// HoldMerge stops every merge of the project after a failed post-merge hook (see SCENARIOS MG-4).
	HoldMerge HoldKind = "merge"
	// HoldCI stops fresh workers and merges while CI on main is red, until FixTask merges (see SCENARIOS MG-8).
	HoldCI HoldKind = "ci"
	// HoldStop stops every merge and every fresh worker after a failed post-merge hook under post_merge_fail
	// stop_all (see SCENARIOS MG-9).
	HoldStop HoldKind = "stop"
	// HoldRelease stops every merge of the project but its release PR's until that PR is merged or closed; workers
	// keep running (see SCENARIOS MG-31).
	HoldRelease HoldKind = "release"
)

// AllHoldKinds lists every HoldKind.
var AllHoldKinds = []HoldKind{HoldMerge, HoldCI, HoldStop, HoldRelease}

// ParseHoldKind reads a stored hold kind; an unknown value is ErrUnknownValue.
func ParseHoldKind(s string) (HoldKind, error) { return parse("hold kind", s, AllHoldKinds) }

// HoldScope says what lifts a ci hold.
type HoldScope string

// The hold scopes.
const (
	// HoldScopeBase lifts a ci hold when the base head is green or its fix task merges (the default).
	HoldScopeBase HoldScope = "base"
	// HoldScopeBranches lifts a ci hold only when its fix task merges: a green base never does (see SCENARIOS FX-2).
	HoldScopeBranches HoldScope = "branches"
)

// AllHoldScopes lists every HoldScope.
var AllHoldScopes = []HoldScope{HoldScopeBase, HoldScopeBranches}

// ParseHoldScope reads a hold scope; an unknown value is ErrUnknownValue.
func ParseHoldScope(s string) (HoldScope, error) { return parse("hold scope", s, AllHoldScopes) }

// Hold stops further merges (and, for HoldCI and HoldStop, fresh workers) of one project until it is lifted.
type Hold struct {
	ID      string
	Project string
	Kind    HoldKind
	Reason  string
	// FixTask is the task whose merge lifts a HoldCI; empty for the other kinds.
	FixTask TaskID
	// PR is the release PR a HoldRelease waits for; 0 for the other kinds.
	PR int
	// BaseSHA is the base head a ci hold opened for; empty for a hold opened by hand.
	BaseSHA string
	// Scope says what lifts a ci hold; the zero value reads as HoldScopeBase.
	Scope HoldScope
	// PRs are the open PRs whose red a HoldScopeBranches hold covers.
	PRs       []int
	CreatedAt time.Time
	LiftedAt  time.Time
}

// StopsMerge reports whether h stops the merge of task, whose PR is pr: a ci hold spares its fix task, a release
// hold its own PR (see SCENARIOS MG-4, MG-8, MG-31).
func (h Hold) StopsMerge(task TaskID, pr int) bool {
	switch h.Kind {
	case HoldCI:
		return h.FixTask != task
	case HoldRelease:
		return pr == 0 || pr != h.PR
	}
	return true
}

// Lock is one project lock row: the holder and its lease (concept C-LOCK).
type Lock struct {
	Project string
	// Holder is the task or run ID that took the lock.
	Holder     string
	AcquiredAt time.Time
	ExpiresAt  time.Time
}

// Expired reports whether the lease has run out at now; an expired lock is free to take.
func (l Lock) Expired(now time.Time) bool { return !now.Before(l.ExpiresAt) }
