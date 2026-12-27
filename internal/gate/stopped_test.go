package gate_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// The workflow run fanind stopped on headSHA, one it did not, and the minutes of the stop and its rerun.
const (
	stoppedRun = 7
	otherRun   = 9
	stopMinute = 10
	againAt    = 20
)

// stoppedTarget is a target whose run stoppedRun fanind cancelled on headSHA at stopMinute.
func stoppedTarget() gate.Target {
	tg := githubTarget()
	tg.Stopped = gate.StoppedCI{Head: headSHA, Runs: []int64{stoppedRun}, At: start.Add(stopMinute * time.Minute)}
	return tg
}

// answeredTarget is stoppedTarget whose run was started again at againAt.
func answeredTarget() gate.Target {
	tg := stoppedTarget()
	tg.Stopped.Answered, tg.Stopped.Rerun = true, []int64{stoppedRun}
	tg.Stopped.RerunAt = start.Add(againAt * time.Minute)
	return tg
}

func ofRun(id int64, c forge.Check) forge.Check {
	c.RunID = id
	return c
}

// see SCENARIOS GH-120, GH-121
func TestGateStoppedCI(t *testing.T) {
	ready := review(forge.CheckSuccess, 5, "")
	notReady := review(forge.CheckFailure, 5, "no docs")
	job := func(state forge.CheckState, minute int) forge.Check {
		return ofRun(stoppedRun, check("ci", state, minute))
	}
	waits := func(names ...string) gate.Result {
		res := pendingFor(gate.WaitStopped)
		res.Head, res.Pending = headSHA, names
		return res
	}
	moved := stoppedTarget()
	moved.Stopped.Head = "older"
	stale := stoppedTarget()
	stale.EarlierReds = []gate.EarlierRed{{Head: headSHA, At: start.Add(9 * time.Minute)}}
	greenRes := gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}
	lint := ofRun(stoppedRun, check("lint", forge.CheckFailure, stopMinute-1))
	for _, tc := range []struct {
		name string
		tg   gate.Target
		pr   forge.PR
		want gate.Result
	}{
		{"GH-120_a_check_fanind_cancelled_is_pending_not_red", stoppedTarget(),
			openPR(job(forge.CheckCancelled, 11), ready), waits("ci")},
		{"GH-120_a_job_that_failed_because_its_needs_were_cancelled_is_pending", stoppedTarget(),
			openPR(job(forge.CheckFailure, 11), ready), waits("ci")},
		{"GH-120_a_stopped_run_whose_jobs_read_skipped_is_not_green", stoppedTarget(),
			openPR(job(forge.CheckSkipped, 11), ready), waits()},
		{"GH-120_a_not_ready_review_decides_a_stopped_head_without_its_CI", stoppedTarget(),
			openPR(job(forge.CheckCancelled, 11), notReady), redAt(gate.CauseReview, "review: not ready: no docs")},
		{"GH-120_a_check_that_failed_before_the_cancel_stays_red", stoppedTarget(),
			openPR(job(forge.CheckCancelled, 11), lint, ready), redFor(gate.CauseCI, "failed: lint failure")},
		{"GH-120_the_old_attempt_shown_after_the_rerun_is_pending", answeredTarget(),
			openPR(job(forge.CheckCancelled, 11), ready), func() gate.Result {
				res := pendingFor(gate.WaitChecks)
				res.Running, res.Pending = gate.Jobs{Count: 1}, []string{"ci"}
				return res
			}()},
		{"GH-120_a_green_rerun_is_green", answeredTarget(), openPR(job(forge.CheckSuccess, 25), ready), greenRes},
		{"GH-120_a_rerun_that_fails_is_red", answeredTarget(), openPR(job(forge.CheckFailure, 25), ready),
			redFor(gate.CauseCI, "failed: ci failure")},
		{"GH-121_a_rerun_cancelled_again_is_red", answeredTarget(), openPR(job(forge.CheckCancelled, 25), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-121_a_check_of_a_run_fanind_did_not_stop_is_red", stoppedTarget(),
			openPR(ofRun(otherRun, check("ci", forge.CheckCancelled, 11)), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-121_a_cancelled_check_on_another_head_is_red", moved, openPR(job(forge.CheckCancelled, 11), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-121_a_cancelled_check_without_a_stop_is_red", githubTarget(), openPR(job(forge.CheckCancelled, 11), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mustRead(t, &fakeForge{reads: []read{{pr: tc.pr}}}, tc.tg)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Read (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("GH-120_a_red_that_awaits_its_own_rerun_keeps_that_wait", func(t *testing.T) {
		got := mustRead(t, &fakeForge{reads: []read{{pr: openPR(job(forge.CheckCancelled, 11),
			ofRun(otherRun, check("lint", forge.CheckFailure, 8)), ready)}}}, stale)
		if got.Wait != gate.WaitRerun || got.Rerun == nil {
			t.Errorf("Read = %+v, want the wait of the fix round's re-run", got)
		}
	})

	t.Run("GH-120_the_wait_for_the_rerun_is_told_to_the_scheduler_and_ends_at_the_wait_limits", func(t *testing.T) {
		pr := openPR(job(forge.CheckCancelled, 11), ready)
		step, armed := drive(t, &fakeForge{reads: []read{{pr: pr}}}, limits(), stoppedTarget())
		if !step.Final || step.Stopped || step.Result.Cause != gate.CauseTimeout {
			t.Errorf("last step = %+v, want a timeout RED that asks for no rerun", step)
		}
		if len(armed) == 0 || armed[0].Kind != gate.TimerWait {
			t.Errorf("timers = %v, want gate_wait timers", kinds(armed))
		}
	})
}
