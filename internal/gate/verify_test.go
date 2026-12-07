package gate_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/scope"
)

const failDesc = "fail: see evidence in fanin"

func verifyStatus(state forge.CheckState, minute int, text string) forge.Check {
	c := check(gate.VerifyContext, state, minute)
	c.Description = text
	return c
}

func verifyTarget() gate.Target {
	t := githubTarget()
	t.VerifyRequired = true
	return t
}

// runningBuild is the PENDING result of the one running check "build".
func runningBuild() gate.Result {
	res := runningFor(1, 0)
	res.Pending = []string{"build"}
	return res
}

// see SCENARIOS VF-10, VF-31
func TestGitHubVerifyStage(t *testing.T) {
	ci := check("ci", forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 2, "")
	notReady := review(forge.CheckFailure, 2, "a blocker")
	okVerify := verifyStatus(forge.CheckSuccess, 1, "pass")
	tests := []struct {
		name string
		pr   forge.PR
		want gate.Result
	}{
		{"VF-10_no_verify_status_with_green_ci_is_no_verify", openPR(ci, ready),
			redAt(gate.CauseNoVerify, "no verify for head "+headSHA)},
		{"VF-10_no_verify_comes_before_no_review", openPR(ci),
			redAt(gate.CauseNoVerify, "no verify for head "+headSHA)},
		{"VF-10_a_failed_verify_is_verify_with_its_description", openPR(ci, ready, verifyStatus(forge.CheckFailure, 1, failDesc)),
			redAt(gate.CauseVerify, "verify: failed: "+failDesc)},
		{"VF-10_a_failed_verify_without_description", openPR(ci, ready, verifyStatus(forge.CheckFailure, 1, "")),
			redAt(gate.CauseVerify, "verify: failed")},
		{"VF-10_verify_comes_before_a_review_that_is_not_ready", openPR(ci, notReady, verifyStatus(forge.CheckFailure, 1, failDesc)),
			redAt(gate.CauseVerify, "verify: failed: "+failDesc)},
		{"VF-10_an_unknown_verify_state_is_failed_never_a_pass", openPR(ci, ready, verifyStatus(forge.CheckState("weird"), 1, "")),
			redAt(gate.CauseVerify, "verify: failed")},
		{"VF-10_a_pending_verify_has_no_verdict_yet", openPR(ci, ready, verifyStatus(forge.CheckPending, 1, "")),
			redAt(gate.CauseNoVerify, "verify has no verdict")},
		{"VF-10_an_expected_verify_is_no_status", openPR(ci, ready, expected(gate.VerifyContext)),
			redAt(gate.CauseNoVerify, "no verify for head "+headSHA)},
		{"VF-10_a_passed_verify_then_the_review_rule_applies", openPR(ci, okVerify),
			redAt(gate.CauseNoReview, "no review for head "+headSHA)},
		{"VF-10_a_passed_verify_and_a_review_not_ready", openPR(ci, okVerify, notReady),
			redAt(gate.CauseReview, "review: not ready: a blocker")},
		{"VF-10_a_passed_verify_and_a_ready_review_is_green", openPR(ci, okVerify, ready),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"VF-10_the_newest_verify_status_counts", openPR(ci, ready, verifyStatus(forge.CheckFailure, 1, failDesc),
			verifyStatus(forge.CheckSuccess, 3, "pass")),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"VF-10_ci_failed_wins_over_verify", openPR(check("build", forge.CheckFailure, 1), ready,
			verifyStatus(forge.CheckFailure, 1, failDesc)),
			redFor(gate.CauseCI, "failed: build failure")},
		{"VF-10_ci_pending_waits_before_verify", openPR(ci, check("build", forge.CheckPending, 1), ready),
			runningBuild()},
		{"VF-10_verify_alone_is_no_ci", openPR(okVerify), pendingFor(gate.WaitNoChecks)},
		{"VF-10_verify_and_scope_alone_are_no_ci", openPR(okVerify, check(scope.Context, forge.CheckSuccess, 1)),
			pendingFor(gate.WaitNoChecks)},
		{"VF-10_conflict_wins_over_verify", func() forge.PR {
			pr := openPR(ci, ready)
			pr.Mergeable = forge.MergeableConflicted
			return pr
		}(), redFor(gate.CauseConflict, string(forge.MergeableConflicted))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mustRead(t, answer(tt.pr), verifyTarget())
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Read (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("VF-10_a_required_fanin_verify_is_not_an_unposted_ci_check", func(t *testing.T) {
		tg := at(verifyTarget(), 3, "ci", gate.VerifyContext)
		got := mustRead(t, answer(openPR(ci, ready, okVerify)), tg)
		want := gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS VF-31
func TestGateWithoutVerifyIsUnchanged(t *testing.T) {
	ci := check("ci", forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 2, "")
	tests := []struct {
		name string
		pr   forge.PR
		want gate.Result
	}{
		{"VF-31_green", openPR(ci, ready),
			gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}},
		{"VF-31_no_review", openPR(ci), redAt(gate.CauseNoReview, "no review for head "+headSHA)},
		{"VF-31_review_not_ready", openPR(ci, review(forge.CheckFailure, 2, "x")),
			redAt(gate.CauseReview, "review: not ready: x")},
		{"VF-31_failed_ci", openPR(check("build", forge.CheckFailure, 1), ready), redFor(gate.CauseCI, "failed: build failure")},
		{"VF-31_pending_ci", openPR(ci, check("build", forge.CheckPending, 1), ready), runningBuild()},
		{"VF-31_no_checks", openPR([]forge.Check{}...), pendingFor(gate.WaitNoChecks)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mustRead(t, answer(tt.pr), githubTarget())
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Read (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("VF-31_a_verify_status_is_ignored_when_verify_is_not_required", func(t *testing.T) {
		got := mustRead(t, answer(openPR(ci, ready, verifyStatus(forge.CheckFailure, 1, failDesc))), githubTarget())
		want := gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS VF-10
func TestGiteaVerifyStage(t *testing.T) {
	ci := check("ci", forge.CheckSuccess, 0)
	tg := giteaTarget()
	tg.VerifyRequired = true
	t.Run("VF-10_gitea_without_verify_status_is_no_verify", func(t *testing.T) {
		f := answer(openPR(ci))
		f.files = []string{mainGo}
		got := mustRead(t, f, tg)
		if diff := cmp.Diff(redAt(gate.CauseNoVerify, "no verify for head "+headSHA), got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
	t.Run("VF-10_gitea_failed_verify_is_verify_not_ci", func(t *testing.T) {
		f := answer(openPR(ci, verifyStatus(forge.CheckFailure, 1, failDesc)))
		f.files = []string{mainGo}
		got := mustRead(t, f, tg)
		if diff := cmp.Diff(redAt(gate.CauseVerify, "verify: failed: "+failDesc), got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
	t.Run("VF-10_gitea_passed_verify_is_green_by_files", func(t *testing.T) {
		f := answer(openPR(ci, verifyStatus(forge.CheckSuccess, 1, "pass")))
		f.files = []string{mainGo}
		got := mustRead(t, f, tg)
		want := gate.Result{Verdict: gate.GreenCode, Title: title, Head: headSHA}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
	t.Run("VF-10_gitea_verify_alone_is_no_ci", func(t *testing.T) {
		got := mustRead(t, answer(openPR(verifyStatus(forge.CheckSuccess, 1, "pass"))), tg)
		if diff := cmp.Diff(pendingFor(gate.WaitNoChecks), got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
	t.Run("VF-31_gitea_without_verify_required_is_unchanged", func(t *testing.T) {
		f := answer(openPR(ci))
		f.files = []string{mainGo}
		got := mustRead(t, f, giteaTarget())
		want := gate.Result{Verdict: gate.GreenCode, Title: title, Head: headSHA}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
	t.Run("VF-10_gitea_mirror_passes_through_the_verify_stage", func(t *testing.T) {
		m := &fakeMirror{res: gate.MirrorResult{Passed: true}}
		mt := mirrorTarget(m)
		mt.VerifyRequired = true
		pr := mirrorPR()
		got := mustRead(t, answer(pr), mt)
		if diff := cmp.Diff(redAt(gate.CauseNoVerify, "no verify for head "+headSHA), got); diff != "" {
			t.Errorf("without a verify status (-want +got):\n%s", diff)
		}
		pr.Checks = append(pr.Checks, verifyStatus(forge.CheckSuccess, 3, "pass"))
		got = mustRead(t, answer(pr), mt)
		want := gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("with a passed verify (-want +got):\n%s", diff)
		}
	})
}
