package gate

import (
	"context"

	"github.com/polandy/fanin/internal/timingfix"
)

// CauseTimingFix is a PR whose diff only loosens test timing; the worker fixes the root cause (SCENARIOS QL-39).
const CauseTimingFix Cause = "timing_fix"

// TimingFixReason is the last reason of a CauseTimingFix RED: what the worker does instead.
const TimingFixReason = "the diff only loosens test timing (a longer timeout, retry, sleep, slow, skip or fixme) " +
	"without a production or test-seam change; fix the root cause: give the production code a deterministic seam " +
	"(a completion signal, a settled state, an injected clock), assert on it in the test, and name the cause under " +
	"`Root cause:` in the PR description"

// maxTimingLines caps the timing lines a CauseTimingFix RED names.
const maxTimingLines = 5

// timingCheck reports whether t's PR needs the timing check now: every other check green, or only the review missing,
// so the check runs before a review run is spent.
func timingCheck(t Target, res Result) bool {
	return t.TimingCheck && (res.Verdict.IsGreen() || (res.Verdict == Red && res.Cause == CauseNoReview))
}

// timingGuard turns res RED with CauseTimingFix when the PR's diff only loosens test timing; an unreadable diff is
// an error wrapping ErrUnreadable, never a pass.
func timingGuard(ctx context.Context, r Reader, t Target, res Result) (Result, error) {
	patches, err := readPatches(ctx, r, t, "the timing check")
	if err != nil {
		return Result{}, err
	}
	in := make([]timingfix.Patch, 0, len(patches))
	for _, p := range patches {
		in = append(in, timingfix.Patch{File: p.Path, Patch: p.Patch})
	}
	found := timingfix.Only(in)
	if len(found) == 0 {
		return res, nil
	}
	reasons := make([]string, 0, maxTimingLines+1)
	for _, f := range found[:min(len(found), maxTimingLines)] {
		reasons = append(reasons, f.File+": "+f.Line)
	}
	out := red(CauseTimingFix, append(reasons, TimingFixReason)...)
	out.Head = res.Head
	return out, nil
}
