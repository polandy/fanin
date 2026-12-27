package model

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// AttrRedCause is the RedCause of a red gate_verdict (SCENARIOS RC-1).
const AttrRedCause = "red_cause"

// RedCause is the stable key a red gate verdict is classified into for the worker lessons (SCENARIOS RC-1).
type RedCause string

// The red causes.
const (
	RedLint        RedCause = "lint"
	RedTest        RedCause = "test"
	RedCoverage    RedCause = "coverage"
	RedScope       RedCause = "scope"
	RedCommitOrder RedCause = "commit-order"
	RedScreenshots RedCause = "screenshots"
	RedE2E         RedCause = "e2e"
	RedConflict    RedCause = "conflict"
	RedReview      RedCause = "review"
	RedVerify      RedCause = "verify"
	// RedInfra is a red the worker cannot prevent: a runner or network failure, a cancelled run, a rate limit.
	RedInfra RedCause = "infra"
	// RedOther is a red no rule names.
	RedOther RedCause = "other"
)

// AllRedCauses lists every RedCause.
var AllRedCauses = []RedCause{RedLint, RedTest, RedCoverage, RedScope, RedCommitOrder, RedScreenshots, RedE2E,
	RedConflict, RedReview, RedVerify, RedInfra, RedOther}

// LessonCauses lists the causes a worker checklist may name: all but infra and other.
var LessonCauses = slices.DeleteFunc(slices.Clone(AllRedCauses), func(c RedCause) bool { return !c.Lesson() })

// Lesson reports whether c may reach a worker checklist; infra and other are counted in the stats only.
func (c RedCause) Lesson() bool {
	return c != RedInfra && c != RedOther && slices.Contains(AllRedCauses, c)
}

// Intervention reports whether c is the kind key of an owner workaround, the cause of a learn task that no red
// verdict feeds (SCENARIOS LR-10).
func (c RedCause) Intervention() bool { return slices.Contains(AllInterventionKinds, string(c)) }

// LearnCause reports whether a learn task may be queued for c: a lesson cause or an owner workaround kind.
func (c RedCause) LearnCause() bool { return c.Lesson() || c.Intervention() }

// checkRules map a fragment of a failed check name or its failing step to a cause, in priority order.
var checkRules = []struct {
	cause RedCause
	frags []string
}{
	{RedCommitOrder, []string{"commit-order", "commit order", "commit_order", "test-first", "test first"}},
	{RedScreenshots, []string{"screenshot"}},
	{RedScope, []string{"scope", "allowed_paths", "allowed paths"}},
	{RedCoverage, []string{"coverage", "ratchet"}},
	{RedLint, []string{"lint", "vet", "fmt", "staticcheck", "prettier"}},
	{RedE2E, []string{"e2e", "playwright", "integration", "end-to-end"}},
	{RedTest, []string{"test"}},
}

// infraFrags mark a failed check whose cause is the CI itself, not the change.
var infraFrags = []string{"operation was canceled", "operation was cancelled", "run was canceled", "run was cancelled",
	"job was canceled", "job was cancelled", "rate limit", "runner has received a shutdown", "lost communication",
	"no runner", "runner lost", "dial tcp", "i/o timeout", "connection reset", "connection refused",
	"could not resolve host", "temporary failure in name resolution", "502 bad gateway", "503 service unavailable",
	"startup_failure", "no space left on device"}

// ClassifyRed is the cause of a red verdict with reason, the failed checks and text (its red key and summary). An
// empty reason is an old verdict, read from its text. The text only picks a key and is never shown.
func ClassifyRed(reason GateReason, checks []string, text string) RedCause {
	lower := strings.ToLower(text)
	switch reason {
	case ReasonConflict, ReasonBehind:
		return RedConflict
	case ReasonReviewNotReady:
		return RedReview
	case ReasonVerifyFailed:
		return RedVerify
	case ReasonChecksPending:
		return RedInfra
	case ReasonTimingFix:
		return RedTest
	case ReasonClosed, ReasonGuardedPath, ReasonLearned, ReasonLearnModifiesCode:
		return RedOther
	case "":
		if len(checks) == 0 {
			switch {
			case strings.Contains(lower, "conflict"):
				return RedConflict
			case strings.Contains(lower, "review"):
				return RedReview
			}
		}
	}
	return classifyCI(checks, lower)
}

func classifyCI(checks []string, lower string) RedCause {
	if containsAny(lower, infraFrags) {
		return RedInfra
	}
	names := strings.ToLower(strings.Join(checks, "\n"))
	for _, in := range []string{names, lower} {
		for _, r := range checkRules {
			if containsAny(in, r.frags) {
				return r.cause
			}
		}
	}
	return RedOther
}

func containsAny(s string, frags []string) bool {
	return slices.ContainsFunc(frags, func(f string) bool { return strings.Contains(s, f) })
}

// RedCauseOf is the cause of a red gate_verdict event: its red_cause attr, or for an older event the key derived
// from its reason, record and summary. ok is false for any other event.
func RedCauseOf(ev Event) (RedCause, bool) {
	if ev.Type != EventGateVerdict {
		return "", false
	}
	if c := RedCause(ev.Attrs[AttrRedCause]); slices.Contains(AllRedCauses, c) {
		return c, true
	}
	verdict, hasVerdict := ev.Attrs[AttrVerdict]
	v, err := ParseGateVerdict(ev.Detail, ev.At)
	switch {
	case hasVerdict && verdict != string(VerdictRed):
		return "", false
	case err != nil && !hasVerdict, err == nil && v.State != VerdictRed:
		return "", false
	}
	return ClassifyRed(GateReason(ev.Attrs[AttrReason]), v.Red, v.Cause+"\n"+v.Summary), true
}

// RedCauseCount is how many red verdicts one cause had.
type RedCauseCount struct {
	Cause RedCause `json:"cause"`
	Count int      `json:"count"`
}

// CountRedCauses counts causes, most frequent first, then by key.
func CountRedCauses(causes []RedCause) []RedCauseCount {
	n := map[RedCause]int{}
	for _, c := range causes {
		n[c]++
	}
	out := make([]RedCauseCount, 0, len(n))
	for c, k := range n {
		out = append(out, RedCauseCount{Cause: c, Count: k})
	}
	slices.SortFunc(out, func(a, b RedCauseCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(string(a.Cause), string(b.Cause)))
	})
	return out
}

// RedCauseRow is one red gate verdict with its cause, as the stats and the lessons read it.
type RedCauseRow struct {
	TaskID  TaskID
	Project string
	Cause   RedCause
	At      time.Time
}
