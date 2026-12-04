package gate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/scope"
)

// GitHub returns the verdict of a GitHub PR as read with its head checks (see SCENARIOS GH-1 to GH-4). The review
// is the newest ReviewContext status on the head; review findings wait until CI settles. A PENDING on checks names
// the required checks nobody posted yet (see SCENARIOS GH-20).
func GitHub(pr forge.PR, t Target) Result {
	if pr.State != forge.StateOpen {
		return red(CauseClosed, fmt.Sprintf("PR is %s, not %s", pr.State, forge.StateOpen))
	}
	var ci []forge.Check
	var review *forge.Check
	for i, c := range pr.Checks {
		if c.Name != ReviewContext {
			ci = append(ci, c)
			continue
		}
		if c.Expected {
			continue
		}
		if review == nil || c.UpdatedAt.After(review.UpdatedAt) {
			review = &pr.Checks[i]
		}
	}
	ci = latestPerCheck(ci)
	verdict := reviewReason(review, pr.HeadSHA)
	adv := advisory(ci, t.Required)
	held := ci
	if len(adv) > 0 {
		held = slices.DeleteFunc(slices.Clone(ci), func(c forge.Check) bool { return slices.Contains(adv, c.Name) && c.State == forge.CheckPending })
	}
	bad, queued, running := sortChecks(held, t.Now)
	missing := notStarted(ci, t.Required)
	if res, ok := redAll(pr.Mergeable == forge.MergeableConflicted, bad, review != nil, verdict); ok {
		return res
	}
	switch {
	case queued.Count+running.Count > 0:
		res := waitFor(queued, running, missing, pendingNames(held))
		res.Advisory = adv
		return res
	case len(missing) > 0 && hasCI(ci):
		res := pending(WaitRequired)
		res.Unposted, res.Pending, res.Advisory = missing, pendingNames(held), adv
		res.Head = pr.HeadSHA
		return res
	case len(adv) > 0 && !t.AdvisoryDone:
		res := pending(WaitAdvisory)
		res.Pending, res.Advisory = adv, adv
		return res
	case !hasCI(ci):
		return pending(WaitNoChecks)
	case pr.Mergeable != forge.MergeableYes:
		return pending(WaitMergeable)
	case review == nil:
		res := red(CauseNoReview, verdict)
		res.Head, res.Advisory = pr.HeadSHA, adv
		return res
	case verdict != "":
		res := red(CauseReview, verdict)
		res.Head, res.Advisory = pr.HeadSHA, adv
		return res
	}
	res := green(Green, pr.Title, pr.HeadSHA)
	res.Reviewer, res.Advisory = ReviewContext, adv
	return res
}

// redAll is the one RED that names a conflict, failed checks and a review on the head that is not ready, the
// first of them as Cause; ok is false when there is neither a conflict nor a failed check.
func redAll(conflict bool, bad []string, reviewed bool, verdict string) (Result, bool) {
	var res Result
	add := func(c Cause, reason string) {
		if res.Verdict == "" {
			res = red(c, reason)
			return
		}
		res.Also = append(res.Also, c)
		res.Reasons = append(res.Reasons, reason)
	}
	if conflict {
		add(CauseConflict, string(forge.MergeableConflicted))
	}
	if len(bad) > 0 {
		add(CauseCI, "failed: "+strings.Join(bad, ", "))
	}
	if res.Verdict == "" {
		return res, false
	}
	if reviewed && verdict != "" {
		add(CauseReview, verdict)
	}
	return res, true
}

// reviewReason is why the review keeps the PR red, or "" when it is ready for this head.
func reviewReason(review *forge.Check, head string) string {
	switch {
	case review == nil:
		return fmt.Sprintf("no review for head %s", head)
	case review.State == forge.CheckSuccess:
		return ""
	case review.State == forge.CheckPending || review.State == forge.CheckSkipped:
		return "review has no verdict"
	case review.Description == "":
		return "review: not ready"
	}
	return "review: not ready: " + review.Description
}

// hasCI reports whether checks hold a check of the project's own CI; fanin's own fanin/scope status is none.
func hasCI(checks []forge.Check) bool {
	for _, c := range checks {
		if c.Name != scope.Context {
			return true
		}
	}
	return false
}

// latestPerCheck keeps one run per check name (see SCENARIOS GH-24, GH-25): the run that started last wins, so a
// cancelled run is dropped only when a newer run exists; runs without a start time fall back to a cancelled run
// replacing nothing, an unfinished run beating a finished one, then the newest finish.
// Expected checks and the order of the first sighting of each name are kept.
func latestPerCheck(checks []forge.Check) []forge.Check {
	best := make(map[string]int, len(checks))
	for i, c := range checks {
		if c.Expected {
			continue
		}
		j, seen := best[c.Name]
		if !seen || supersedes(c, checks[j]) {
			best[c.Name] = i
		}
	}
	out := make([]forge.Check, 0, len(best))
	for i, c := range checks {
		if c.Expected || best[c.Name] == i {
			out = append(out, c)
		}
	}
	return out
}

// supersedes reports whether run a replaces run b of the same check: the later start wins; without both start
// times an unfinished run replaces a finished one (a queued run has no time) and a cancelled run replaces nothing.
func supersedes(a, b forge.Check) bool {
	if !a.StartedAt.IsZero() && !b.StartedAt.IsZero() {
		return !a.StartedAt.Before(b.StartedAt)
	}
	if cancelled := a.State == forge.CheckCancelled; cancelled != (b.State == forge.CheckCancelled) {
		return !cancelled
	}
	if unfinished := a.State == forge.CheckPending; unfinished != (b.State == forge.CheckPending) {
		return unfinished
	}
	return !a.UpdatedAt.Before(b.UpdatedAt)
}
