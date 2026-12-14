package model

import (
	"slices"
	"strings"
	"time"
)

// SuspectTest is one report of a test that a worker found red for a cause outside its diff (see SCENARIOS BR-2).
type SuspectTest struct {
	Project string
	// Test is the test's SuspectKey.
	Test   string
	TaskID TaskID
	RunID  RunID
	// FixTask is the fix task this report queued, or empty.
	FixTask TaskID
	At      time.Time
}

// HoldCheckKey leads the suspect key of a base check a ci hold names, to tell it from a test.
const HoldCheckKey = "check:"

// HoldParkedFix is the part of a hold-parked task's detail that names the hold's fix task; the argument is its ID.
const HoldParkedFix = "until fix %s merges"

// SharedRedPrefix leads the reason of a ci hold that a red shared by several PRs on a green base opened, followed
// by the red checks: "fix red CI shared by PRs: <checks>" (SCENARIOS FX-3).
const SharedRedPrefix = "fix red CI shared by PRs: "

// CIFixPrefix leads the title of a task that fixes a red base branch: "fix red CI on <base>: <checks>".
const CIFixPrefix = "fix red CI on "

// FixChecks returns the base branch and the failing checks a CI fix title names; ok is false for another title.
func FixChecks(title string) (base string, checks []string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(title), CIFixPrefix)
	if !ok {
		return "", nil, false
	}
	base, list, found := strings.Cut(rest, ": ")
	if !found {
		return "", nil, false
	}
	for c := range strings.SplitSeq(list, ",") {
		if c = strings.TrimSpace(c); c != "" {
			checks = append(checks, c)
		}
	}
	slices.Sort(checks)
	return base, checks, len(checks) > 0
}
