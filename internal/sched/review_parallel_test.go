package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// parallelConfig is mergeConfig with alpha's gate waiting on pending checks and reviewing in parallel when set.
func parallelConfig(parallel bool) config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Gate = config.Gate{GitHub: config.GitHubGate{WatchTimeout: config.Duration(30 * time.Minute),
		MaxWaits: 12}, ReviewParallel: parallel}
	return cfg
}

// ciPending is pr with its CI check pending.
func ciPending(pr forge.PR) forge.PR {
	pr.Checks = append([]forge.Check(nil), pr.Checks...)
	pr.Checks[0].State = forge.CheckPending
	return pr
}

// ciFailed is pr with its CI check failed.
func ciFailed(pr forge.PR) forge.PR {
	pr.Checks = append([]forge.Check(nil), pr.Checks...)
	pr.Checks[0].State = forge.CheckFailure
	return pr
}

// lateReview makes the reviewer's first review wait for its cancel and return its outcome after hold closes.
func (rv *fakeReviewer) lateReview(t *testing.T) {
	rv.hold, rv.held, rv.cancelled = make(chan struct{}), make(chan struct{}, 1), make(chan struct{}, 1)
	rv.late = true
	t.Cleanup(func() {
		select {
		case <-rv.hold:
		default:
			close(rv.hold)
		}
	})
}

// see SCENARIOS GH-44
func TestParallelReviewStart(t *testing.T) {
	parallel(t)
	t.Run("GH-44_the_review_starts_while_CI_runs_and_green_waits_for_both", func(t *testing.T) {
		r, rv := reviewRig(t, parallelConfig(true), ciPending(noReviewPR(headFirst)), ciPending(greenAt(headFirst)))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state while reviewed = %s, want %s", got, model.TaskGating)
		}
		close(rv.hold)
		r.until(r.hasEvent("a1", model.EventReviewPosted))
		r.quiet()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state with a ready review and pending CI = %s, want %s", got, model.TaskGating)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none before CI is green", got)
		}
		r.f.answer(greenAt(headFirst))
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS GH-45
func TestParallelReviewCIRed(t *testing.T) {
	parallel(t)
	t.Run("GH-45_CI_red_while_the_review_runs_is_a_fix_nudge_and_the_review_result_is_dropped", func(t *testing.T) {
		r, rv := reviewRig(t, parallelConfig(true), ciPending(noReviewPR(headFirst)))
		rv.lateReview(t)
		rv.verdict = model.ReviewNotReady
		rv.blockers = [][]model.Blocker{{openBlocker("B1", model.BlockerMustFix)}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		r.f.answer(ciFailed(noReviewPR(headFirst)))
		r.advance(gate.WatchInterval)
		if text := r.nudgedWith(run, 1); !strings.Contains(text, "failed: ci") {
			t.Errorf("nudge = %q, want the failed CI", text)
		}
		r.await(rv.cancelled)
		r.until(r.runIn(run.ID, model.RunWorking))
		close(rv.hold)
		r.until(r.logged(LeaseStaleLog))
		r.quiet()
		if n := r.events("a1", model.EventReviewPosted); len(n) != 0 {
			t.Errorf("review_posted = %q, want none from the cancelled review", n)
		}
		if got := r.ledgerOf(prNumber); len(got) != 0 {
			t.Errorf("blocker ledger = %v, want empty", got)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 1 {
			t.Errorf("nudges = %q, want only the fix nudge", got)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
	})
}

// see SCENARIOS GH-46
func TestParallelReviewBlockers(t *testing.T) {
	parallel(t)
	t.Run("GH-46_review_blockers_while_CI_is_pending_are_a_review_nudge", func(t *testing.T) {
		r, rv := reviewRig(t, parallelConfig(true), ciPending(noReviewPR(headFirst)),
			ciPending(headed(reviewRedPR(), headFirst)))
		rv.verdict = model.ReviewNotReady
		rv.blockers = [][]model.Blocker{{openBlocker("B1", model.BlockerMustFix)}}
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		if !strings.Contains(text, reviewNote) || strings.Contains(text, "failed: ci") {
			t.Errorf("nudge = %q, want the review and no CI failure", text)
		}
		if got := r.ledgerOf(prNumber); len(got) != 1 {
			t.Errorf("blocker ledger = %v, want B1", got)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 1 {
			t.Errorf("nudges = %q, want one", n)
		}
	})

	t.Run("GH-46_a_red_check_and_blockers_of_the_same_head_are_one_nudge", func(t *testing.T) {
		r, rv := reviewRig(t, parallelConfig(true), ciPending(noReviewPR(headFirst)),
			ciFailed(headed(reviewRedPR(), headFirst)))
		rv.verdict = model.ReviewNotReady
		rv.blockers = [][]model.Blocker{{openBlocker("B1", model.BlockerMustFix)}}
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		if !strings.Contains(text, "failed: ci") || !strings.Contains(text, reviewNote) {
			t.Errorf("nudge = %q, want the CI failure and the review", text)
		}
		r.quiet()
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 1 {
			t.Errorf("nudges = %q, want one", n)
		}
	})
}

// see SCENARIOS GH-47
func TestParallelReviewNewHead(t *testing.T) {
	parallel(t)
	t.Run("GH-47_a_new_head_cancels_the_old_review_and_its_late_result_changes_nothing", func(t *testing.T) {
		r, rv := reviewRig(t, parallelConfig(true), ciPending(noReviewPR(headFirst)), forge.PR{},
			greenAt(headPushed))
		rv.lateReview(t)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		r.headSeen(projAlpha, headBranch)
		r.until(func() bool { return r.loopOf("a1").GatedHead == headFirst })
		r.f.answer(ciPending(noReviewPR(headPushed)))
		r.headSeen(projAlpha, headBranch)
		r.await(rv.cancelled)
		r.quiet()
		if got := rv.reviewed(); len(got) != 1 {
			t.Errorf("reviewed heads = %v, want no second review while the old one runs", got)
		}
		close(rv.hold)
		r.until(r.taskIn("a1", model.TaskDone))
		if !strings.Contains(r.logs.String(), LeaseStaleLog) {
			t.Errorf("log lacks %q", LeaseStaleLog)
		}
		if diff := cmp.Diff([]string{headFirst, headPushed}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventReviewPosted); len(n) != 1 {
			t.Errorf("review_posted = %q, want one for the new head", n)
		}
		if got := r.run(run.ID).State; got != model.RunSucceeded {
			t.Errorf("run = %s, want %s", got, model.RunSucceeded)
		}
	})
}

// see SCENARIOS GH-48
func TestSerialReview(t *testing.T) {
	parallel(t)
	t.Run("GH-48_review_parallel_false_reviews_only_after_green_CI", func(t *testing.T) {
		r, rv := reviewRig(t, parallelConfig(false), ciPending(noReviewPR(headFirst)), greenAt(headFirst))
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.timers("a1")[gate.TimerWait] != (time.Time{}) })
		r.quiet()
		if got := rv.reviewed(); len(got) != 0 {
			t.Errorf("reviewed heads = %v, want none while CI runs", got)
		}
		r.f.answer(noReviewPR(headFirst))
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})
}
