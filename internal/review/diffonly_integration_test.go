//go:build integration

package review_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
)

// readBack is the history entry fanind reads back from the review_result of res.
func readBack(res review.Result) review.PastReview {
	return review.PastReview{Head: res.HeadSHA, Kind: res.Kind, Decisions: res.Decisions, Base: res.Base,
		MergeBase: res.MergeBase, Earlier: res.Since}
}

// reviewAt reviews the head of r after r.since, whose fanin/review is state, with the history h, the PR body, the
// ledger and the reviewer's answer.
func reviewAt(r *readyRepo, h []review.PastReview, state forge.StatusState, body string, ledger []model.Blocker,
	answer string) (review.Result, string) {
	r.t.Helper()
	return r.review(func(f *fakeForge, req *review.Request, _ *promptRunner, _ *review.Config) {
		f.pr.Body = body
		f.statuses[0].State = state
		f.comments[1][1] = comment(10, answer)
		req.History, req.Ledger = h, ledger
	})
}

// see SCENARIOS OC-87, OC-88: a run told to read only the diff since a not-ready review is recorded as a fix diff,
// so the history fanind reads back keeps the newest whole review as the baseline and counts that run.
func TestDiffOnlyChainRealGitOC87(t *testing.T) {
	decided := func(item string) string { return "## Decisions (self)\n\n- " + item + "\n" }
	ready := withBlockers("["+followUpJSON+"]", kindReady)
	// diffOnlyAfterWhole is a whole not-ready review W with body, then a fix push that changes a file W's text does
	// not name, reviewed with an open ledger blocker and the PR body after; it returns both results.
	diffOnlyAfterWhole := func(t *testing.T, r *readyRepo, body, after string) []review.Result {
		t.Helper()
		w, _ := reviewAt(r, nil, forge.StatusSuccess, body, nil, notReadyBody)
		if w.Kind != model.ReviewWhole {
			t.Fatalf("first review kind %q, want %s", w.Kind, model.ReviewWhole)
		}
		r.kept = notReadyBody
		r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
		d, p := reviewAt(r, []review.PastReview{readBack(w)}, forge.StatusFailure, after, openFollowUp(), ready)
		if d.Kind != model.ReviewFixDiff || d.Since != w.HeadSHA || d.Fallback != "" {
			t.Fatalf("diff-only review kind %q since %q fallback %q, want %s since %s", d.Kind, d.Since, d.Fallback,
				model.ReviewFixDiff, w.HeadSHA)
		}
		if !strings.Contains(p, diffOnly) || strings.Contains(p, incrementalMark) {
			t.Fatalf("prompt does not order the diff since the last review only:\n%s", p)
		}
		r.since, r.kept = r.head(), ""
		return []review.Result{w, d}
	}
	history := func(res []review.Result) []review.PastReview {
		var h []review.PastReview
		for _, x := range res {
			h = append(h, readBack(x))
		}
		return h
	}

	t.Run("OC-87_a_diff_only_run_counts_toward_the_third_whole_review", func(t *testing.T) {
		r := newReadyRepo(t, 100)
		res := diffOnlyAfterWhole(t, r, "", "")
		r.commit(map[string]string{"internal/more.go": ownLine + "\n"})
		part, _ := reviewAt(r, history(res), forge.StatusSuccess, "", openFollowUp(), ready)
		if part.Kind != model.ReviewNewPart {
			t.Fatalf("review after the ready diff-only run kind %q fallback %q, want %s", part.Kind, part.Fallback,
				model.ReviewNewPart)
		}
		r.since = r.head()
		r.commit(map[string]string{"internal/last.go": ownLine + "\n"})
		got, _ := reviewAt(r, history(append(res, part)), forge.StatusSuccess, "", openFollowUp(), ready)
		if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackThird {
			t.Errorf("Result kind %q fallback %q, want %s for %q", got.Kind, got.Fallback, model.ReviewWhole,
				review.FallbackThird)
		}
	})
	t.Run("OC-87_a_diff_only_run_sets_no_decisions_baseline", func(t *testing.T) {
		r := newReadyRepo(t, 100)
		res := diffOnlyAfterWhole(t, r, decided("took option A"), decided("took option B"))
		r.commit(map[string]string{"internal/more.go": ownLine + "\n"})
		got, _ := reviewAt(r, history(res), forge.StatusSuccess, decided("took option B"), openFollowUp(), ready)
		if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackDecisions {
			t.Errorf("Result kind %q fallback %q, want %s for %q", got.Kind, got.Fallback, model.ReviewWhole,
				review.FallbackDecisions)
		}
	})
}
