package gate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/scope"
)

// see SCENARIOS GH-1, GH-2, GH-3, GH-4, GH-17, FP-6, UI-11
// TestGitHubVerdicts also covers the newest run per check (see SCENARIOS GH-24).
func TestGitHubVerdicts(t *testing.T) {
	ci := check("ci", forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 5, "")
	withPR := func(edit func(*forge.PR)) forge.PR {
		pr := openPR()
		edit(&pr)
		return pr
	}
	tests := []struct {
		name string
		pr   forge.PR
		want gate.Result
	}{
		{"GH-1_open_mergeable_checks_passed_review_ready", openPR(), gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"GH-1_skipped_check_is_fine", openPR(ci, check("docs", forge.CheckSkipped, 1), ready),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"GH-2_no_review_for_this_head", openPR(ci), gate.Result{Verdict: gate.Red, Cause: gate.CauseNoReview,
			Head: headSHA, Reasons: []string{"no review for head " + headSHA}}},
		{"GH-2_verdict_not_ready", openPR(ci, review(forge.CheckFailure, 5, "tests miss GH-3")),
			redAt(gate.CauseReview, "review: not ready: tests miss GH-3")},
		{"GH-2_not_ready_without_text", openPR(ci, review(forge.CheckFailure, 5, "")),
			redAt(gate.CauseReview, "review: not ready")},
		{"GH-2_no_verdict", openPR(ci, review(forge.CheckPending, 5, "")),
			redAt(gate.CauseReview, "review has no verdict")},
		{"GH-2_only_the_newest_review_counts_red", openPR(ci, review(forge.CheckSuccess, 5, ""),
			review(forge.CheckFailure, 9, "regressed")),
			redAt(gate.CauseReview, "review: not ready: regressed")},
		{"GH-2_only_the_newest_review_counts_green", openPR(ci, review(forge.CheckSuccess, 9, ""),
			review(forge.CheckFailure, 5, "old")),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"GH-3_checks_running", openPR(ci, check("lint", forge.CheckPending, 1), review(forge.CheckFailure, 5, "x")),
			runningFor(1, 0)},
		{"GH-3_no_checks_yet", openPR(ready),
			pendingFor(gate.WaitNoChecks)},
		{"SC-2_a_scope_status_alone_is_no_CI", openPR(check(scope.Context, forge.CheckSuccess, 1), ready),
			pendingFor(gate.WaitNoChecks)},
		{"SC-2_a_failed_scope_is_a_CI_red", openPR(ci, check(scope.Context, forge.CheckFailure, 1), ready),
			redFor(gate.CauseCI, "failed: "+scope.Context+" failure")},
		{"GH-3_mergeable_unknown", withPR(func(pr *forge.PR) { pr.Mergeable = forge.MergeableUnknown }),
			pendingFor(gate.WaitMergeable)},
		{"GH-24_green_newest_with_a_cancelled_older_run_is_green", openPR(check("ci", forge.CheckCancelled, 3),
			check("ci", forge.CheckSuccess, 2), ready),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"GH-24_a_cancelled_run_finishing_after_the_newer_green_start_is_not_red", openPR(check("ci", forge.CheckSuccess, 1),
			check("ci", forge.CheckCancelled, 4), ready),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"GH-24_a_cancelled_older_run_beside_a_running_newest_is_running", openPR(check("ci", forge.CheckCancelled, 1),
			check("ci", forge.CheckPending, 2), ready), runningFor(1, 0)},
		{"GH-24_a_queued_rerun_without_a_time_beside_an_older_green_run_is_pending", openPR(check("ci", forge.CheckSuccess, 1),
			queuedZeroTime("ci"), ready), func() gate.Result {
			res := pendingFor(gate.WaitQueued)
			res.Queued = gate.Jobs{Count: 1}
			return res
		}()},
		{"GH-24_only_a_cancelled_run_is_red", openPR(check("ci", forge.CheckCancelled, 2), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-24_red_newest_with_a_green_older_run_is_red", openPR(check("ci", forge.CheckSuccess, 1),
			check("ci", forge.CheckFailure, 3), ready), redFor(gate.CauseCI, "failed: ci failure")},
		{"GH-24_green_newest_with_a_red_older_run_is_green", openPR(check("ci", forge.CheckFailure, 1),
			check("ci", forge.CheckSuccess, 3), ready),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"GH-4_failed_check_ahead_of_running_with_review_reasons", openPR(check("lint", forge.CheckPending, 1),
			check("ci", forge.CheckFailure, 2), check("e2e", forge.CheckCancelled, 3), review(forge.CheckFailure, 5, "no docs")),
			alsoFor(redFor(gate.CauseCI, "failed: ci failure, e2e cancelled", "review: not ready: no docs"),
				gate.CauseReview)},
		{"GH-4_failed_check_with_ready_review", openPR(check("ci", forge.CheckFailure, 2), ready),
			redFor(gate.CauseCI, "failed: ci failure")},
		{"GH-17_conflict_failed_checks_and_a_red_review_are_one_RED", withPR(func(pr *forge.PR) {
			pr.Mergeable = forge.MergeableConflicted
			pr.Checks = []forge.Check{check("ci", forge.CheckFailure, 2), review(forge.CheckFailure, 5, "no docs")}
		}), alsoFor(redFor(gate.CauseConflict, string(forge.MergeableConflicted), "failed: ci failure",
			"review: not ready: no docs"), gate.CauseCI, gate.CauseReview)},
		{"GH-17_a_conflict_with_running_checks_is_red_at_once", withPR(func(pr *forge.PR) {
			pr.Mergeable = forge.MergeableConflicted
			pr.Checks = []forge.Check{check("ci", forge.CheckPending, 2)}
		}), redFor(gate.CauseConflict, string(forge.MergeableConflicted))},
		{"GH-17_failed_checks_without_a_review_name_no_review", openPR(check("ci", forge.CheckFailure, 2)),
			redFor(gate.CauseCI, "failed: ci failure")},
		{"GH-4_conflicting", withPR(func(pr *forge.PR) { pr.Mergeable = forge.MergeableConflicted }),
			redFor(gate.CauseConflict, string(forge.MergeableConflicted))},
		{"GH-4_not_open", withPR(func(pr *forge.PR) { pr.State = forge.StateMerged }),
			redFor(gate.CauseClosed, "PR is MERGED, not OPEN")},
		{"FP-6_unknown_check_state_is_failed", openPR(check("ci", "weird", 0), ready),
			redFor(gate.CauseCI, "failed: ci weird")},
		{"GH-20_a_required_check_nobody_posted_keeps_the_gate_pending_and_is_named",
			openPR(ci, expected("deploy"), ready), withHead(requiredFor("deploy"))},
		{"GH-20_an_expected_review_nobody_posted_is_no_review", openPR(ci, expected(gate.ReviewContext)),
			gate.Result{Verdict: gate.Red, Cause: gate.CauseNoReview, Head: headSHA,
				Reasons: []string{"no review for head " + headSHA}}},
		{"FP-6_unknown_mergeable_is_never_green", withPR(func(pr *forge.PR) { pr.Mergeable = "" }),
			pendingFor(gate.WaitMergeable)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mustRead(t, answer(tc.pr), githubTarget())
			got.Pending = nil // the names are covered by TestPendingChecksAreNamed
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Read (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS GD-6: a force-pushed head carries no status yet, so the ready review of the old head gives no verdict.
func TestGitHubRewrittenHeadHasNoVerdict(t *testing.T) {
	const rewritten = "fedcba654321"
	ready := openPR()
	if got := mustRead(t, answer(ready), githubTarget()); got.Verdict != gate.Green || got.Head != headSHA {
		t.Fatalf("Read before the rewrite = %+v, want GREEN on %s", got, headSHA)
	}
	pr := openPR(check("ci", forge.CheckSuccess, 10))
	pr.HeadSHA = rewritten
	want := gate.Result{Verdict: gate.Red, Cause: gate.CauseNoReview, Head: rewritten,
		Reasons: []string{"no review for head " + rewritten}}
	if diff := cmp.Diff(want, mustRead(t, answer(pr), githubTarget())); diff != "" {
		t.Errorf("GD-6: Read after the rewrite (-want +got):\n%s", diff)
	}
}

// see SCENARIOS GH-5
func TestGitHubUnreadable(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"GH-5_pr_unreadable", forge.ErrUnreadable},
		{"GH-5_review_time_unreadable", errors.Join(forge.ErrUnreadable, errBroken)},
		{"GH-5_network", forge.ErrNetwork},
		{"GH-5_not_found", forge.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := gate.Read(context.Background(), failing(tc.err), githubTarget())
			if !errors.Is(err, gate.ErrUnreadable) || !errors.Is(err, tc.err) {
				t.Fatalf("Read err = %v, want gate.ErrUnreadable wrapping %v", err, tc.err)
			}
			if diff := cmp.Diff(gate.Result{}, got); diff != "" {
				t.Errorf("an unreadable gate gave a verdict (-want +got):\n%s", diff)
			}
		})
	}
}

func TestReadRefusesBadTargets(t *testing.T) {
	for _, tc := range []struct {
		name string
		tg   gate.Target
	}{
		{"GT-6_no_pr_number", gate.Target{Kind: forge.KindGitea, Repo: repo}},
		{"GT-6_no_repo", gate.Target{Kind: forge.KindGitHub, Number: number}},
		{"unknown_kind", gate.Target{Kind: "svn", Repo: repo, Number: number}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := answer(openPR())
			if _, err := gate.Read(context.Background(), f, tc.tg); !errors.Is(err, forge.ErrInvalidRequest) {
				t.Fatalf("Read err = %v, want forge.ErrInvalidRequest", err)
			}
			if f.prCalls+f.fileCall != 0 {
				t.Errorf("forge calls = %d PR + %d Files, want none", f.prCalls, f.fileCall)
			}
		})
	}
}

func TestResultString(t *testing.T) {
	for _, tc := range []struct {
		res  gate.Result
		want string
	}{
		{gate.Result{Verdict: gate.Green, Title: title, Head: headSHA}, "GREEN " + title},
		{gate.Result{Verdict: gate.GreenDocs, Title: title, Head: headSHA}, "GREEN docs " + title},
		{gate.Result{Verdict: gate.Pending, Reasons: []string{"no checks"}}, "PENDING: no checks"},
		{redFor(gate.CauseCI, "a", "b"), "RED: a; b"},
		{gate.Result{Verdict: gate.Red}, "RED"},
	} {
		if got := tc.res.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
	for _, v := range gate.AllVerdicts {
		if want := v == gate.Green || v == gate.GreenDocs || v == gate.GreenCode; v.IsGreen() != want {
			t.Errorf("%s.IsGreen() = %t, want %t", v, v.IsGreen(), want)
		}
	}
}

// withHead is res for the PR head, as a GitHub pending on required checks names it.
func withHead(res gate.Result) gate.Result {
	res.Head = headSHA
	return res
}

// TestCancelledCheckByStart (see SCENARIOS GH-25): a cancelled run counts only as the latest run of its check by start time.
func TestCancelledCheckByStart(t *testing.T) {
	green := gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}
	tests := []struct {
		name   string
		checks []forge.Check
		want   gate.Result
		nudge  bool
	}{
		{"GH-25_cancelled_then_a_newer_pending_run_is_pending", []forge.Check{run("ci", forge.CheckCancelled, 1, 5),
			run("ci", forge.CheckPending, 3, 3), review(forge.CheckSuccess, 9, "")}, func() gate.Result {
			res := runningFor(1, 0)
			res.Pending = []string{"ci"}
			return res
		}(), false},
		{"GH-25_cancelled_then_a_newer_green_run_is_green", []forge.Check{run("ci", forge.CheckCancelled, 1, 5),
			run("ci", forge.CheckSuccess, 3, 6), review(forge.CheckSuccess, 9, "")}, green, false},
		{"GH-25_the_latest_run_cancelled_beside_an_older_green_run_is_red", []forge.Check{run("ci", forge.CheckSuccess, 1, 2),
			run("ci", forge.CheckCancelled, 3, 5), review(forge.CheckSuccess, 9, "")},
			redFor(gate.CauseCI, "failed: ci cancelled"), true},
		{"GH-25_the_latest_run_cancelled_beside_an_older_red_run_is_red", []forge.Check{run("ci", forge.CheckFailure, 1, 2),
			run("ci", forge.CheckCancelled, 3, 5), review(forge.CheckSuccess, 9, "")},
			redFor(gate.CauseCI, "failed: ci cancelled"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := gate.GitHub(openPR(tt.checks...), githubTarget())
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("verdict (-want +got):\n%s", diff)
			}
			if nudged := got.Verdict == gate.Red && got.Cause == gate.CauseCI; nudged != tt.nudge {
				t.Errorf("fix nudge = %v, want %v", nudged, tt.nudge)
			}
		})
	}
}

// see SCENARIOS GH-39, GH-41
func TestGitHubParallelReview(t *testing.T) {
	ci := check("ci", forge.CheckPending, 1)
	tests := []struct {
		name     string
		pr       forge.PR
		parallel bool
		want     gate.Result
	}{
		{"GH-41_review_blockers_while_CI_runs_are_a_review_red", openPR(ci, review(forge.CheckFailure, 5, "no docs")),
			true, redAt(gate.CauseReview, "review: not ready: no docs")},
		{"GH-39_a_ready_review_while_CI_runs_stays_pending", openPR(ci, review(forge.CheckSuccess, 5, "")),
			true, runningFor(1, 0)},
		{"GH-39_a_review_in_progress_while_CI_runs_stays_pending", openPR(ci, review(forge.CheckPending, 5, "")),
			true, runningFor(1, 0)},
		{"GH-39_no_review_while_CI_runs_stays_pending", openPR(ci), true, runningFor(1, 0)},
		{"GH-43_serial_review_blockers_while_CI_runs_wait_for_CI", openPR(ci, review(forge.CheckFailure, 5, "no docs")),
			false, runningFor(1, 0)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tg := githubTarget()
			tg.ReviewParallel = tc.parallel
			got := mustRead(t, answer(tc.pr), tg)
			got.Pending = nil
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Read (-want +got):\n%s", diff)
			}
		})
	}
}
