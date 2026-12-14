package model

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// CIConclusion is how a stored check run ended.
type CIConclusion string

// The conclusions a stored run has; a pending, skipped or expected check is not stored.
const (
	CIConclusionSuccess   CIConclusion = "success"
	CIConclusionFailure   CIConclusion = "failure"
	CIConclusionCancelled CIConclusion = "cancelled"
)

// CIBranch is the branch kind of a stored run; the gate reads PR heads only, so `main` is reserved.
type CIBranch string

// The branch kinds.
const (
	CIBranchPR   CIBranch = "pr"
	CIBranchMain CIBranch = "main"
)

// CIReason is the red-CI taxonomy of a failed run.
type CIReason string

// The red-CI reasons.
const (
	CIReasonTest      CIReason = "test"
	CIReasonLint      CIReason = "lint"
	CIReasonBuild     CIReason = "build"
	CIReasonSpecGuard CIReason = "spec_guard"
	CIReasonInfra     CIReason = "infra"
	CIReasonTimeout   CIReason = "timeout"
	CIReasonOther     CIReason = "other"
)

// CIRetention is how long reverts and the daily CI counts are kept.
const CIRetention = 400 * 24 * time.Hour

// CIDetailRetention is how long single CI runs are kept before they are folded into daily counts.
const CIDetailRetention = 30 * 24 * time.Hour

// CIDetailCutoff is the UTC midnight before which runs are kept as daily counts only.
func CIDetailCutoff(now time.Time) time.Time { return now.Add(-CIDetailRetention).Truncate(Day) }

// ErrCICode is a CI conclusion or reason without a stored code, or a stored code without a value.
var ErrCICode = errors.New("unknown CI code")

// ciConclusionCodes are the stored codes of the conclusions; a code is never reused.
var ciConclusionCodes = []CIConclusion{1: CIConclusionSuccess, 2: CIConclusionFailure, 3: CIConclusionCancelled}

// ciReasonCodes are the stored codes of the reasons; 0 is none, a code is never reused.
var ciReasonCodes = []CIReason{0: "", 1: CIReasonTest, 2: CIReasonLint, 3: CIReasonBuild, 4: CIReasonSpecGuard,
	5: CIReasonInfra, 6: CIReasonTimeout, 7: CIReasonOther}

func ciCode[T comparable](table []T, v T, what string) (int, error) {
	for i, x := range table {
		if x == v && (i > 0 || what == ciReasonWhat) {
			return i, nil
		}
	}
	return 0, fmt.Errorf("%w: CI %s %v has no stored code; add it to the %s table in internal/model", ErrCICode, what, v, what)
}

func ciValue[T any](table []T, code int, what string) (T, error) {
	var zero T
	if code < 0 || code >= len(table) || (code == 0 && what != ciReasonWhat) {
		return zero, fmt.Errorf("%w: stored CI %s code %d is unknown; this build reads codes up to %d", ErrCICode, what,
			code, len(table)-1)
	}
	return table[code], nil
}

const (
	ciConclusionWhat = "conclusion"
	ciReasonWhat     = "reason"
)

// CIConclusions are the stored conclusions in code order.
func CIConclusions() []CIConclusion { return append([]CIConclusion(nil), ciConclusionCodes[1:]...) }

// CIConclusionCode is the stored code of a conclusion.
func CIConclusionCode(c CIConclusion) (int, error) {
	return ciCode(ciConclusionCodes, c, ciConclusionWhat)
}

// CIConclusionOf is the conclusion of a stored code.
func CIConclusionOf(code int) (CIConclusion, error) {
	return ciValue(ciConclusionCodes, code, ciConclusionWhat)
}

// CIReasonCode is the stored code of a reason; none is 0.
func CIReasonCode(r CIReason) (int, error) { return ciCode(ciReasonCodes, r, ciReasonWhat) }

// CIReasonOf is the reason of a stored code.
func CIReasonOf(code int) (CIReason, error) { return ciValue(ciReasonCodes, code, ciReasonWhat) }

// CIDay is the runs of one check, conclusion and reason in a project on one UTC day, folded from the single runs.
type CIDay struct {
	Day        time.Time
	Project    string
	Check      string
	Conclusion CIConclusion
	Reason     CIReason
	Runs       int
	Flakes     int
	// DurationSum adds the durations of the day's runs; a run without a start adds zero.
	DurationSum time.Duration
}

// RevertWindow is how long after a merge a revert PR counts against it.
const RevertWindow = 24 * time.Hour

// ciRule maps check-name fragments to a reason.
type ciRule struct {
	reason    CIReason
	fragments []string
}

// ciRules is the default name table, first match wins.
var ciRules = []ciRule{
	{CIReasonSpecGuard, []string{"scenario", "spec", "guard", "schema", "docs-check"}},
	{CIReasonLint, []string{"lint", "fmt", "vet", "vuln", "format"}},
	{CIReasonBuild, []string{"build", "compile", "vendor"}},
	{CIReasonTest, []string{"test", "e2e", "integration", "unit"}},
	{CIReasonInfra, []string{"runner", "setup", "checkout", "infra", "cache"}},
}

// ClassifyCI is the reason of a run: none for a success, timeout for a cancelled run, else the first default rule
// whose fragment is in the check name, else other.
func ClassifyCI(check string, c CIConclusion) CIReason {
	switch c {
	case CIConclusionSuccess:
		return ""
	case CIConclusionCancelled:
		return CIReasonTimeout
	}
	name := strings.ToLower(check)
	for _, r := range ciRules {
		for _, f := range r.fragments {
			if strings.Contains(name, f) {
				return r.reason
			}
		}
	}
	return CIReasonOther
}

// CIRun is one stored check run of a PR head.
type CIRun struct {
	Project    string
	TaskID     TaskID
	PR         int
	Head       string
	Check      string
	Conclusion CIConclusion
	Reason     CIReason
	Branch     CIBranch
	// StartedAt is zero for a commit status or a run the forge gave no start.
	StartedAt  time.Time
	FinishedAt time.Time
	// Duration is zero when StartedAt is.
	Duration time.Duration
	// Flake marks a green run on a head where the same check ran red before.
	Flake bool
}

// CIRevert is a revert PR tied to the merge it undoes.
type CIRevert struct {
	Project    string
	PR         int
	TaskID     TaskID
	RevertedPR int
	// RevertedTask is the task whose merge was reverted.
	RevertedTask TaskID
	MergedAt     time.Time
	SeenAt       time.Time
}

var revertTitle = regexp.MustCompile(`^Revert "`)
var prNumber = regexp.MustCompile(`#(\d+)`)

// RevertOf reports the PR number a revert title undoes, the last #N of `Revert "<title> (#N)"`.
func RevertOf(title string) (int, bool) {
	if !revertTitle.MatchString(title) {
		return 0, false
	}
	all := prNumber.FindAllStringSubmatch(title, -1)
	if len(all) == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(all[len(all)-1][1])
	return n, err == nil && n > 0
}

// CIObservation is what one gate read saw on a PR head: its completed checks and the PR title.
type CIObservation struct {
	Project string
	TaskID  TaskID
	PR      int
	Head    string
	Title   string
	Runs    []CIRun
}

// ShortSHA is how many characters of a commit SHA the owner sees.
const ShortSHA = 7

// TitlePR reports the PR number a squash-merge headline ends with, the last #N of the title.
func TitlePR(title string) (int, bool) {
	all := prNumber.FindAllStringSubmatch(title, -1)
	if len(all) == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(all[len(all)-1][1])
	return n, err == nil && n > 0
}
