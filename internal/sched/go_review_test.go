package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// goReviewRig is a review rig under merge.policy go whose PR a1 is ready without a ready head, as a gate that
// stalled before its review leaves it; its forge then answers at, its reviewer posts posts in turn and the review
// text reads as text.
func goReviewRig(t *testing.T, text string, at forge.PR, posts ...forge.PR) (*mergeRig, *fakeReviewer) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Merge.Policy = config.MergePolicyGo
	r, rv := reviewRig(t, cfg, greenAt(headFirst), posts...)
	if text != "" {
		r.reviewText = &fakeReviewText{text: text}
	}
	r.start()
	r.readyPR()
	r.quiet()
	r.stop()
	r.dropReadyHead("a1")
	r.restartWith(func(*fakeRuntime) {})
	r.quiet()
	r.f.answer(at)
	return r, rv
}

// goVerifyRig is goReviewRig for a project whose verify is required: its forge answers at, a PR without a verify.
func goVerifyRig(t *testing.T, at forge.PR) (*mergeRig, *fakeVerifier) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Merge.Policy = config.MergePolicyGo
	r, v, _ := verifyRigWith(t, cfg, greenAt(headFirst))
	r.gates.(*fakeGates).verifyRequired = false
	r.start()
	r.readyPR()
	r.quiet()
	r.stop()
	r.dropReadyHead("a1")
	r.restartWith(func(*fakeRuntime) {})
	r.quiet()
	r.gates.(*fakeGates).verifyRequired = true
	r.f.answer(at)
	return r, v
}

// blockersText is the review comment of a Not ready review with the blocker b1.
const blockersText = "Blockers\n- b1: fix b1"

// see SCENARIOS VF-10
func TestGoVerify(t *testing.T) {
	parallel(t)
	t.Run("VF-10_a_go_on_a_green_head_without_a_verify_starts_the_verify_and_nudges_nobody", func(t *testing.T) {
		r, v := goVerifyRig(t, noVerifyPR(headFirst))
		v.hold, v.held = make(chan struct{}), make(chan struct{}, 1)
		defer close(v.hold)
		r.goMerge("a1")
		r.await(v.held)
		if diff := cmp.Diff([]string{headFirst}, v.verified()); diff != "" {
			t.Errorf("verified heads (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
	})
}

// see SCENARIOS OC-41
func TestGoReview(t *testing.T) {
	parallel(t)
	t.Run("OC-41_a_go_on_a_green_head_without_a_review_starts_the_review_and_nudges_nobody", func(t *testing.T) {
		r, rv := goReviewRig(t, "", noReviewPR(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		defer close(rv.hold)
		r.goMerge("a1")
		r.await(rv.held)
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		if logs := r.logs.String(); !strings.Contains(logs, GoReviews) {
			t.Errorf("log lacks %q:\n%s", GoReviews, logs)
		}
	})

	t.Run("OC-41_a_ready_review_after_the_go_merges_without_another_go", func(t *testing.T) {
		r, rv := goReviewRig(t, "", noReviewPR(headFirst), greenAt(headFirst))
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
	})

	t.Run("OC-41_a_not_ready_review_after_the_go_nudges_its_blockers_and_merges_nothing", func(t *testing.T) {
		r, rv := goReviewRig(t, blockersText, noReviewPR(headFirst), headed(reviewRedPR(), headFirst))
		rv.verdict = model.ReviewNotReady
		rv.blockers = [][]model.Blocker{{openBlocker("b1", model.BlockerMustFix)}}
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventWorkerNudged))
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 1 {
			t.Errorf("nudges = %q, want one", n)
		}
		run := r.run(RunID("a1", 1))
		if text := r.nudgedWith(run, 1); !strings.Contains(text, "fix b1") {
			t.Errorf("nudge = %q, want the blocker b1", text)
		}
		r.noMerge()
	})

	t.Run("OC-41_a_go_on_a_not_ready_review_still_nudges_the_worker", func(t *testing.T) {
		r, rv := goReviewRig(t, "", reviewRedPR())
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventWorkerNudged))
		run := r.run(RunID("a1", 1))
		if text := r.nudgedWith(run, 1); !strings.Contains(text, reviewNote) {
			t.Errorf("nudge = %q, want the review note", text)
		}
		if got := rv.reviewed(); len(got) != 0 {
			t.Errorf("reviewed heads = %v, want none", got)
		}
		r.noMerge()
	})
}

// see SCENARIOS OC-41
func TestGoDuringReview(t *testing.T) {
	parallel(t)
	policies := []struct{ name, policy string }{{"default", ""}, {"go", config.MergePolicyGo}}
	for _, tc := range policies {
		t.Run("OC-41_a_review_that_ends_during_the_re-gate_of_a_go_merges_and_nudges_nobody_policy_"+tc.name, func(t *testing.T) {
			r, rv := goDuringReview(t, tc.policy, "", "", greenAt(headFirst))
			r.until(func() bool {
				return r.task("a1").State == model.TaskDone || len(r.events("a1", model.EventWorkerNudged)) > 0
			})
			if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
				t.Errorf("nudges = %q, want none for a review posted while the gate was read", n)
			}
			if got := r.task("a1").State; got != model.TaskDone {
				t.Errorf("task state = %s, want %s", got, model.TaskDone)
			}
			if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
				t.Errorf("reviewed heads (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{headFirst}, r.m.boundHeads()); diff != "" {
				t.Errorf("bound heads (-want +got):\n%s", diff)
			}
			if logs := r.logs.String(); !strings.Contains(logs, ReviewOutran) {
				t.Errorf("log lacks %q:\n%s", ReviewOutran, logs)
			}
		})
	}

	t.Run("OC-41_a_not_ready_review_that_ends_during_the_re-gate_nudges_its_blockers_once_and_merges_nothing", func(t *testing.T) {
		r, _ := goDuringReview(t, config.MergePolicyGo, "", blockersText, headed(reviewRedPR(), headFirst))
		r.until(r.hasEvent("a1", model.EventWorkerNudged))
		if text := r.nudgedWith(r.run(RunID("a1", 1)), 1); !strings.Contains(text, "fix b1") {
			t.Errorf("nudge = %q, want the blocker b1", text)
		}
		r.noMerge()
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 1 {
			t.Errorf("nudges = %q, want one", n)
		}
	})

	t.Run("MG-50_a_go_before_the_verdict_merges_no_head_pushed_during_the_re-gate", func(t *testing.T) {
		r, _ := goDuringReview(t, config.MergePolicyGo, "", "", greenAt(headPushed))
		r.until(func() bool {
			return len(r.events("a1", model.EventGateVerdict)) > 0 || r.task("a1").State == model.TaskDone
		})
		r.noBackground()
		r.noMerge()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
	})

	t.Run("OC-41_a_go_for_a_head_the_PR_left_during_the_re-gate_merges_nothing_and_ends", func(t *testing.T) {
		r, _ := goDuringReview(t, config.MergePolicyGo, headFirst, "", greenAt(headPushed))
		r.until(func() bool {
			return len(r.events("a1", model.EventGoEnded)) > 0 && len(r.events("a1", model.EventGateVerdict)) > 0 ||
				len(r.events("a1", model.EventWorkerNudged)) > 0
		})
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
		r.noMerge()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
	})
}

// goDuringReview gives the go for a1, bound to goHead unless it is empty, while fanin's review of its head runs, ends
// the review with post while the merge reads the gate and then releases that read.
func goDuringReview(t *testing.T, policy, goHead, text string, post forge.PR) (*mergeRig, *fakeReviewer) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Merge.Policy = policy
	r, rv := reviewRig(t, cfg, noReviewPR(headFirst), post)
	if text != "" {
		r.reviewText = &fakeReviewText{text: text}
		rv.verdict = model.ReviewNotReady
		rv.blockers = [][]model.Blocker{{openBlocker("b1", model.BlockerMustFix)}}
	}
	rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
	r.start()
	r.report(r.startPR("a1", ""), donePR)
	r.await(rv.held)
	read, release := r.f.holdRead(func(pr forge.PR) bool { return !hasReview(pr) })
	if goHead == "" {
		r.goMerge("a1")
	} else {
		r.onLoop(func(ctx context.Context) {
			if err := r.s.ownerGo(ctx, r.alpha(), "a1", goHead); err != nil {
				t.Error(err)
			}
		})
	}
	r.await(read)
	close(rv.hold)
	r.until(r.hasEvent("a1", model.EventReviewPosted))
	release()
	return r, rv
}
