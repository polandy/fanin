package sched

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// withReview is a PR at head whose fanin/review status is ready with desc.
func withReview(head, desc string) forge.PR {
	pr := greenAt(head)
	pr.Checks = append([]forge.Check(nil), pr.Checks...)
	for i := range pr.Checks {
		if pr.Checks[i].Name == gate.ReviewContext {
			pr.Checks[i].Description = desc
		}
	}
	return pr
}

// see SCENARIOS OC-84
func TestUnmarkedReviewRunsAgainOC84(t *testing.T) {
	parallel(t)
	t.Run("OC-84_a_head_fanin_reviewed_before_the_marker_is_reviewed_again_and_then_merges", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), withReview(headFirst, "ready"), greenAt(headFirst))
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst, headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none", n)
		}
	})
}

// see SCENARIOS GH-114
func TestImpostorInTheSchedulerGH114(t *testing.T) {
	fake := func(name string) forge.Check {
		return forge.Check{Name: name, CheckRun: true, State: forge.CheckSuccess}
	}
	t.Run("GH-114_a_check_run_is_no_review_that_holds_a_parallel_one_back", func(t *testing.T) {
		if hasReview(forge.PR{Checks: []forge.Check{fake(gate.ReviewContext)}}) {
			t.Error("a check run counts as the review")
		}
	})
	t.Run("GH-114_the_scope_status_just_posted_replaces_no_check_run", func(t *testing.T) {
		got := withScope(forge.PR{Checks: []forge.Check{fake(scope.Context)}}, forge.StatusSuccess, time.Time{})
		if len(got.Checks) != 2 || !got.Checks[0].CheckRun {
			t.Errorf("checks = %+v, want the check run kept beside the status", got.Checks)
		}
	})
	t.Run("GH-114_the_red_names_the_check_run", func(t *testing.T) {
		c := &ciTap{ok: true, pr: forge.PR{HeadSHA: headFirst, Checks: []forge.Check{fake(gate.ReviewContext)}}}
		got := c.stampRed(gate.Step{Final: true, Result: gate.Result{Verdict: gate.Red, Cause: gate.CauseCI}})
		if diff := cmp.Diff([]string{gate.ReviewContext + gate.ImpostorNote}, got.Failed); diff != "" {
			t.Errorf("failed (-want +got):\n%s", diff)
		}
	})
}
