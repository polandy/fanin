package gate_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	faninreview "github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/scope"
)

// asRun is c as a check run of a workflow or app.
func asRun(c forge.Check) forge.Check {
	c.CheckRun = true
	return c
}

// see SCENARIOS GH-114
func TestCheckRunIsNoOwnStatusGH114(t *testing.T) {
	ci := asRun(check("ci", forge.CheckSuccess, 0))
	ready := review(forge.CheckSuccess, 1, "")
	verified := check(gate.VerifyContext, forge.CheckSuccess, 1)
	verify := func(t *gate.Target) { t.VerifyRequired = true }
	for _, tc := range []struct {
		name   string
		checks []forge.Check
		target func(*gate.Target)
		fake   string
	}{
		{"GH-114_a_successful_check_run_fanin_review_alone", []forge.Check{ci,
			asRun(review(forge.CheckSuccess, 5, ""))}, nil, gate.ReviewContext},
		{"GH-114_a_newer_check_run_over_a_failed_review", []forge.Check{ci, review(forge.CheckFailure, 1, "bad"),
			asRun(review(forge.CheckSuccess, 5, ""))}, nil, gate.ReviewContext},
		{"GH-114_a_check_run_next_to_a_ready_review", []forge.Check{ci, ready,
			asRun(review(forge.CheckSkipped, 5, ""))}, nil, gate.ReviewContext},
		{"GH-114_a_pending_check_run", []forge.Check{ci, ready, asRun(review(forge.CheckPending, 5, ""))}, nil,
			gate.ReviewContext},
		{"GH-114_a_check_run_fanin_verify_for_the_verify", []forge.Check{ci, ready,
			asRun(check(gate.VerifyContext, forge.CheckSuccess, 5))}, verify, gate.VerifyContext},
		{"GH-114_a_check_run_fanin_scope", []forge.Check{ci, ready, verified,
			asRun(check(scope.Context, forge.CheckSuccess, 5))}, verify, scope.Context},
		{"GH-114_a_check_run_fanin_clash_over_a_red_one", []forge.Check{ci, ready,
			check(gate.ClashContext, forge.CheckFailure, 1), asRun(check(gate.ClashContext, forge.CheckSuccess, 5))}, nil,
			gate.ClashContext},
		{"GH-114_a_check_run_fanin_full_with_full_checks_set", []forge.Check{ci, ready, check(chkE2E, forge.CheckSuccess, 1),
			asRun(check(gate.FullContext, forge.CheckSuccess, 5))},
			func(t *gate.Target) { t.FullChecks = []string{chkE2E} }, gate.FullContext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := githubTarget()
			if tc.target != nil {
				tc.target(&target)
			}
			pr := openPR(tc.checks...)
			got := gate.GitHub(pr, target)
			if got.Verdict != gate.Red || got.Cause != gate.CauseCI ||
				!strings.Contains(strings.Join(got.Reasons, "\n"), tc.fake+gate.ImpostorNote) {
				t.Errorf("GitHub = %+v, want a CI red that names the check run %s", got, tc.fake)
			}
			if r := gate.NewReading(pr, got, base, false, false); r.CI != model.GateCIRed {
				t.Errorf("reading = %+v, want CI red", r)
			}
		})
	}
	t.Run("GH-114_other_check_runs_and_fanins_statuses_count_as_before", func(t *testing.T) {
		if got := gate.GitHub(openPR(ci, ready, verified, asRun(check("my/fanin/review", forge.CheckSuccess, 1))),
			githubTarget()); got.Verdict != gate.Green {
			t.Errorf("GitHub = %+v, want green", got)
		}
	})
}

// see SCENARIOS OC-84, GH-118
func TestUnmarkedReviewIsNotQuickGreenOC84(t *testing.T) {
	old := review(forge.CheckSuccess, 1, "")
	old.Description = "ready: only merges the base into reviewed head abc"
	got := gate.GitHub(openPR(check(ciCheck, forge.CheckSuccess, 0), old), fullTarget())
	wantFull(t, got, gate.Red, false, false, chkE2E, chkRender)
	if got.Cause != gate.CauseNoReview || !got.Unmarked {
		t.Errorf("GitHub = %+v, want a missing review, unmarked", got)
	}
}

// see SCENARIOS OC-84
func TestUnmarkedReviewOC84(t *testing.T) {
	ci := check("ci", forge.CheckSuccess, 0)
	for name, desc := range map[string]string{
		"OC-84_a_ready_review_from_before_the_marker": "ready",
		"OC-84_a_carried_one_from_before_the_marker":  "ready: only merges the base into reviewed head 0123456789ab",
	} {
		t.Run(name, func(t *testing.T) {
			pr := openPR(ci, review(forge.CheckFailure, 1, "older"), review(forge.CheckSuccess, 5, desc))
			got := gate.GitHub(pr, githubTarget())
			if got.Verdict != gate.Red || got.Cause != gate.CauseNoReview || !got.Unmarked || got.Head != headSHA {
				t.Errorf("GitHub = %+v, want an unmarked head without a review", got)
			}
			if r := gate.NewReading(pr, got, base, false, false); r.Review != model.GateReviewNone {
				t.Errorf("review = %s, want %s", r.Review, model.GateReviewNone)
			}
		})
	}
	t.Run("OC-84_what_fanind_posts_now_counts", func(t *testing.T) {
		for _, desc := range []string{faninreview.DescriptionReady, faninreview.BaseMergeText(headSHA),
			faninreview.SkipText, faninreview.AcceptText, ""} {
			if got := gate.GitHub(openPR(ci, review(forge.CheckSuccess, 5, desc)), githubTarget()); got.Verdict != gate.Green {
				t.Errorf("GitHub with the review %q = %+v, want green", desc, got)
			}
			if n := len([]rune(desc)); n > faninreview.DescriptionLimit {
				t.Errorf("description %q has %d characters, limit %d", desc, n, faninreview.DescriptionLimit)
			}
		}
	})
	t.Run("OC-84_an_old_not_ready_review_stays_red", func(t *testing.T) {
		got := gate.GitHub(openPR(ci, review(forge.CheckFailure, 5, faninreview.DescriptionNotReady)), githubTarget())
		if got.Verdict != gate.Red || got.Cause != gate.CauseReview || got.Unmarked {
			t.Errorf("GitHub = %+v, want the review red", got)
		}
	})
	t.Run("OC-84_no_review_at_all_is_not_unmarked", func(t *testing.T) {
		if got := gate.GitHub(openPR(ci), githubTarget()); got.Cause != gate.CauseNoReview || got.Unmarked {
			t.Errorf("GitHub = %+v, want no review and no mark", got)
		}
	})
}
