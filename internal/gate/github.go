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
	pr.Checks = OwnChecks(pr.Checks)
	var ci []forge.Check
	var review, verify, clash *forge.Check
	for i, c := range pr.Checks {
		if c.Name == ClashContext {
			clash = newest(clash, &pr.Checks[i])
			continue
		}
		if c.Name == VerifyContext {
			if !c.Expected && (verify == nil || c.UpdatedAt.After(verify.UpdatedAt)) {
				verify = &pr.Checks[i]
			}
			continue
		}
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
	unmarked := review != nil && Unmarked(*review)
	if unmarked {
		review = nil
	}
	ci = forge.LatestPerCheck(ci)
	verdict := reviewReason(review, pr.HeadSHA)
	adv := advisory(ci, t.Required)
	held := ci
	if len(adv) > 0 {
		held = slices.DeleteFunc(slices.Clone(ci), func(c forge.Check) bool { return slices.Contains(adv, c.Name) && c.State == forge.CheckPending })
	}
	bad, queued, running := sortChecks(held, t.Now)
	missing := notStarted(ci, slices.DeleteFunc(slices.Clone(t.Required), func(n string) bool { return n == VerifyContext }))
	if res, ok := redAll(pr.Mergeable == forge.MergeableConflicted, bad, clashReason(clash), review != nil, verdict); ok {
		return t.awaitRerun(clashHead(res, pr.HeadSHA), pr.HeadSHA, held)
	}
	if t.ReviewParallel && review != nil && reviewDone(review.State) && verdict != "" {
		res := red(CauseReview, verdict)
		res.Head, res.Advisory = pr.HeadSHA, adv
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
	case t.VerifyRequired && verifyReason(verify, pr.HeadSHA) != "":
		res := red(verifyCause(verify), verifyReason(verify, pr.HeadSHA))
		res.Head, res.Advisory = pr.HeadSHA, adv
		return res
	case review == nil:
		res := red(CauseNoReview, verdict)
		res.Head, res.Advisory, res.Unmarked = pr.HeadSHA, adv, unmarked
		return res
	case verdict != "":
		res := red(CauseReview, verdict)
		res.Head, res.Advisory = pr.HeadSHA, adv
		return res
	}
	res := green(Green, pr.Title, pr.HeadSHA)
	res.Draft = pr.Draft
	res.Reviewer, res.Advisory = ReviewContext, adv
	return res
}

// awaitRerun is the PENDING that holds the CI red res back while every failed check of held predates the fix round
// of head (SCENARIOS GH-91); any other red stays.
func (t Target) awaitRerun(res Result, head string, held []forge.Check) Result {
	if res.Cause != CauseCI {
		return res
	}
	bad := slices.DeleteFunc(slices.Clone(held), func(c forge.Check) bool { return !failed(c.State) })
	if !t.staleRed(head, bad) {
		return res
	}
	wait := pending(WaitRerun)
	wait.Head, wait.Rerun = head, &res
	return wait
}

// redAll is the one RED that names a conflict, failed checks, a red clash and a review on the head that is not
// ready, the first of them as Cause; ok is false when there is neither a conflict, a failed check nor a clash.
func redAll(conflict bool, bad []string, clash string, reviewed bool, verdict string) (Result, bool) {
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
	if clash != "" {
		add(CauseClash, clash)
	}
	if res.Verdict == "" {
		return res, false
	}
	if reviewed && verdict != "" {
		add(CauseReview, verdict)
	}
	return res, true
}

// NoReviewPrefix leads the reason of a head without any review; the head follows (SCENARIOS WD-28).
const NoReviewPrefix = "no review for head "

// reviewReason is why the review keeps the PR red, or "" when it is ready for this head.
func reviewReason(review *forge.Check, head string) string {
	switch {
	case review == nil:
		return NoReviewPrefix + head
	case review.State == forge.CheckSuccess:
		return ""
	case review.State == forge.CheckPending || review.State == forge.CheckSkipped:
		return "review has no verdict"
	case review.Description == "":
		return "review: not ready"
	}
	return "review: not ready: " + review.Description
}

// verifyReason is why the verify status keeps the PR red, or "" when it passed on this head.
func verifyReason(verify *forge.Check, head string) string {
	switch {
	case verify == nil:
		return "no verify for head " + head
	case verify.State == forge.CheckSuccess:
		return ""
	case verify.State == forge.CheckPending || verify.State == forge.CheckSkipped:
		return "verify has no verdict"
	case verify.Description == "":
		return "verify: failed"
	}
	return "verify: failed: " + verify.Description
}

// verifyCause is CauseNoVerify for a missing or unfinished verify status and CauseVerify for any other that is
// not a pass.
func verifyCause(verify *forge.Check) Cause {
	if verify == nil || verify.State == forge.CheckPending || verify.State == forge.CheckSkipped {
		return CauseNoVerify
	}
	return CauseVerify
}

// reviewDone reports whether a review status carries a verdict rather than a review still running.
func reviewDone(state forge.CheckState) bool {
	return state != forge.CheckPending && state != forge.CheckSkipped
}

// hasCI reports whether checks hold a check of the project's own CI; fanin's own fanin/scope and fanin/verify
// statuses, fanin/clash and its verify entries are none (GT-14, CH-70).
func hasCI(checks []forge.Check) bool {
	for _, c := range checks {
		if c.Name != scope.Context && c.Name != VerifyContext && c.Name != ClashContext &&
			!strings.HasPrefix(c.Name, VerifyEntryPrefix) {
			return true
		}
	}
	return false
}
