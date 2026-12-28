package gate_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// The workflow run fanind stopped on headSHA, one it did not, and the minutes of the stop and of the end of the stopped attempt.
const (
	stoppedRun = 7
	otherRun   = 9
	stopMinute = 10
	endAt      = 20
)

// stoppedTarget is a target whose run stoppedRun fanind cancelled on headSHA at stopMinute.
func stoppedTarget() gate.Target {
	tg := githubTarget()
	runs := []forge.RunAttempt{{ID: stoppedRun, Attempt: 1}}
	tg.Stopped = gate.StoppedHeads{{Head: headSHA, All: runs, Runs: runs, At: start.Add(stopMinute * time.Minute)}}
	return tg
}

// answeredTarget is stoppedTarget whose run ended at endAt and was started again.
func answeredTarget() gate.Target {
	tg := stoppedTarget()
	tg.Stopped[0].Answered, tg.Stopped[0].Rerun = true, []int64{stoppedRun}
	tg.Stopped[0].Ended = start.Add(endAt * time.Minute)
	return tg
}

func ofRun(id int64, c forge.Check) forge.Check {
	c.RunID = id
	return c
}

// see SCENARIOS GH-123, GH-124
func TestGateStoppedCI(t *testing.T) {
	ready := review(forge.CheckSuccess, 5, "")
	notReady := review(forge.CheckFailure, 5, "no docs")
	job := func(state forge.CheckState, minute int) forge.Check {
		return ofRun(stoppedRun, run("ci", state, minute, minute))
	}
	waits := func(names ...string) gate.Result {
		res := pendingFor(gate.WaitStopped)
		res.Head, res.Pending = headSHA, names
		return res
	}
	moved := stoppedTarget()
	moved.Stopped[0].Head = "older"
	refused := stoppedTarget()
	refused.Stopped[0].Runs = nil
	lost, released := stoppedTarget(), stoppedTarget()
	lost.Stopped[0].Runs, lost.Stopped[0].Answered, lost.Stopped[0].Lost = nil, true, []int64{stoppedRun}
	released.Stopped[0].Runs, released.Stopped[0].Answered = nil, true
	lostRed := redAt(gate.CauseCI, "failed: CI run 7 ended cancelled"+gate.LostNote)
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
		{"GH-123_a_check_fanind_cancelled_is_pending_not_red", stoppedTarget(),
			openPR(job(forge.CheckCancelled, 11), ready), waits("ci")},
		{"GH-123_a_job_that_failed_because_its_needs_were_cancelled_is_pending", stoppedTarget(),
			openPR(job(forge.CheckFailure, 11), ready), waits("ci")},
		{"GH-123_a_stopped_run_whose_jobs_read_skipped_is_not_green", stoppedTarget(),
			openPR(job(forge.CheckSkipped, 11), ready), waits()},
		{"GH-123_a_not_ready_review_decides_a_stopped_head_without_its_CI", stoppedTarget(),
			openPR(job(forge.CheckCancelled, 11), notReady), redAt(gate.CauseReview, "review: not ready: no docs")},
		{"GH-123_a_check_that_failed_before_the_cancel_stays_red", stoppedTarget(),
			openPR(job(forge.CheckCancelled, 11), lint, ready), redFor(gate.CauseCI, "failed: lint failure")},
		{"GH-124_a_check_that_ended_cancelled_before_the_stop_is_red", stoppedTarget(),
			openPR(job(forge.CheckCancelled, stopMinute-1), ready), redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-124_a_check_that_ended_cancelled_at_the_time_of_the_stop_is_red", stoppedTarget(),
			openPR(job(forge.CheckCancelled, stopMinute), ready), redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-124_a_cancelled_check_without_an_end_is_red", stoppedTarget(),
			openPR(ofRun(stoppedRun, forge.Check{Name: "ci", State: forge.CheckCancelled}), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-123_the_old_attempt_shown_after_the_rerun_is_pending", answeredTarget(),
			openPR(job(forge.CheckCancelled, 11), ready), func() gate.Result {
				res := pendingFor(gate.WaitChecks)
				res.Running, res.Pending = gate.Jobs{Count: 1}, []string{"ci"}
				return res
			}()},
		{"GH-123_a_green_rerun_is_green", answeredTarget(), openPR(job(forge.CheckSuccess, 25), ready), greenRes},
		{"GH-123_a_rerun_that_fails_is_red", answeredTarget(), openPR(job(forge.CheckFailure, 25), ready),
			redFor(gate.CauseCI, "failed: ci failure")},
		{"GH-124_a_rerun_cancelled_again_is_red", answeredTarget(), openPR(job(forge.CheckCancelled, 25), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-124_a_check_of_a_run_fanind_did_not_stop_is_red", stoppedTarget(),
			openPR(ofRun(otherRun, check("ci", forge.CheckCancelled, 11)), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-124_a_stop_without_an_accepted_cancel_holds_nothing", refused, openPR(job(forge.CheckCancelled, 11), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-124_an_unconfirmed_cancel_whose_checks_read_skipped_is_not_green", refused,
			openPR(job(forge.CheckSkipped, 11), ready), waits()},
		{"GH-124_an_unconfirmed_cancel_whose_checks_read_success_is_not_green", refused,
			openPR(job(forge.CheckSuccess, 11), ready), waits()},
		{"GH-124_a_run_that_ended_cancelled_and_is_not_rerun_is_red_on_skipped_checks", lost,
			openPR(job(forge.CheckSkipped, 11), ready), lostRed},
		{"GH-124_a_run_that_ended_cancelled_and_is_not_rerun_is_red_on_green_checks", lost,
			openPR(job(forge.CheckSuccess, 11), ready), lostRed},
		{"GH-124_a_run_that_ended_by_itself_releases_the_head", released, openPR(job(forge.CheckSuccess, 11), ready), greenRes},
		{"GH-124_a_cancelled_check_on_another_head_is_red", moved, openPR(job(forge.CheckCancelled, 11), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
		{"GH-124_a_cancelled_check_without_a_stop_is_red", githubTarget(), openPR(job(forge.CheckCancelled, 11), ready),
			redFor(gate.CauseCI, "failed: ci cancelled")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mustRead(t, &fakeForge{reads: []read{{pr: tc.pr}}}, tc.tg)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Read (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("GH-123_a_red_that_awaits_its_own_rerun_keeps_that_wait", func(t *testing.T) {
		got := mustRead(t, &fakeForge{reads: []read{{pr: openPR(job(forge.CheckCancelled, 11),
			ofRun(otherRun, check("lint", forge.CheckFailure, 8)), ready)}}}, stale)
		if got.Wait != gate.WaitRerun || got.Rerun == nil {
			t.Errorf("Read = %+v, want the wait of the fix round's re-run", got)
		}
	})

	t.Run("GH-123_the_wait_for_the_rerun_is_told_to_the_scheduler_and_ends_at_the_wait_limits", func(t *testing.T) {
		pr := openPR(job(forge.CheckCancelled, 11), ready)
		step, armed := drive(t, &fakeForge{reads: []read{{pr: pr}}}, limits(), stoppedTarget())
		if !step.Final || step.Stopped != "" || step.Result.Cause != gate.CauseTimeout {
			t.Errorf("last step = %+v, want a timeout RED that asks for no rerun", step)
		}
		if len(armed) == 0 || armed[0].Kind != gate.TimerWait {
			t.Errorf("timers = %v, want gate_wait timers", kinds(armed))
		}
	})
}

// see SCENARIOS GH-124
func TestGateStopBelongsToTheHead(t *testing.T) {
	const older, newer = "older", "newer"
	other := func(head string) gate.StoppedCI {
		runs := []forge.RunAttempt{{ID: otherRun, Attempt: 1}}
		return gate.StoppedCI{Head: head, All: runs, Runs: runs, At: start.Add(2 * stopMinute * time.Minute)}
	}
	own, answered := stoppedTarget().Stopped[0], answeredTarget().Stopped[0]
	lost := own
	lost.Runs, lost.Answered, lost.Lost = nil, true, []int64{stoppedRun}
	for _, tc := range []struct {
		name    string
		stops   gate.StoppedHeads
		state   forge.CheckState
		verdict gate.Verdict
		wait    gate.Wait
	}{
		{"GH-124_the_stop_of_a_newer_head_keeps_a_skipped_check_waiting", gate.StoppedHeads{other(newer), own},
			forge.CheckSkipped, gate.Pending, gate.WaitStopped},
		{"GH-124_the_stop_of_a_newer_head_keeps_a_cancelled_check_waiting", gate.StoppedHeads{other(newer), own},
			forge.CheckCancelled, gate.Pending, gate.WaitStopped},
		{"GH-124_the_stop_of_an_older_head_changes_nothing", gate.StoppedHeads{own, other(older)}, forge.CheckSuccess,
			gate.Pending, gate.WaitStopped},
		{"GH-124_the_answer_of_the_head_holds_its_old_attempt", gate.StoppedHeads{other(newer), answered}, forge.CheckSuccess,
			gate.Pending, gate.WaitChecks},
		{"GH-124_a_lost_run_of_the_head_is_red", gate.StoppedHeads{other(newer), lost}, forge.CheckSuccess, gate.Red, ""},
		{"GH-124_a_head_never_stopped_is_judged_as_it_is", gate.StoppedHeads{other(newer), other(older)}, forge.CheckSuccess,
			gate.Green, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg := githubTarget()
			tg.Stopped = tc.stops
			pr := openPR(ofRun(stoppedRun, run("ci", tc.state, 11, 11)), review(forge.CheckSuccess, 5, ""))
			got := mustRead(t, &fakeForge{reads: []read{{pr: pr}}}, tg)
			if got.Verdict != tc.verdict || got.Wait != tc.wait {
				t.Errorf("Read = %s, wait %q; want %s, wait %q: %+v", got.Verdict, got.Wait, tc.verdict, tc.wait, got)
			}
		})
	}

	t.Run("GH-124_the_step_names_the_gated_head", func(t *testing.T) {
		tg := githubTarget()
		tg.Stopped = gate.StoppedHeads{other(newer), own}
		pr := openPR(ofRun(stoppedRun, run("ci", forge.CheckSkipped, 11, 11)), review(forge.CheckSuccess, 5, ""))
		w := gate.NewWatcher(answer(pr), clock.NewManual(start), limits(), "p", "t-1", tg)
		if step, err := w.Turn(t.Context(), &fakeTimers{}, gate.State{}); err != nil || step.Stopped != headSHA {
			t.Errorf("step.Stopped = %q, %v; want the gated head %q", step.Stopped, err, headSHA)
		}
	})
}

// see SCENARIOS GH-118, GH-123
func TestGateStoppedCIWithFullChecks(t *testing.T) {
	e2e := func(state forge.CheckState, minute int) forge.Check {
		return ofRun(stoppedRun, run(chkE2E, state, minute, minute))
	}
	render := check(chkRender, forge.CheckSuccess, 2)
	stopped := fullTarget()
	stopped.Stopped = stoppedTarget().Stopped
	answered := fullTarget()
	answered.Stopped = answeredTarget().Stopped
	for _, tc := range []struct {
		name    string
		tg      gate.Target
		e2e     forge.Check
		verdict gate.Verdict
		wait    gate.Wait
		quick   bool
		missing []string
	}{
		{"GH-123_a_full_check_fanind_cancelled_waits_for_its_rerun_and_is_not_quick_green", stopped,
			e2e(forge.CheckCancelled, 11), gate.Pending, gate.WaitStopped, false, []string{chkE2E}},
		{"GH-123_the_old_attempt_of_a_full_check_after_the_rerun_is_missing", answered,
			e2e(forge.CheckCancelled, 11), gate.Pending, gate.WaitFull, true, []string{chkE2E}},
		{"GH-123_a_full_check_green_after_the_rerun_is_all_green", answered,
			e2e(forge.CheckSuccess, 25), gate.Green, "", true, nil},
		{"GH-123_a_full_check_that_fails_after_the_rerun_is_red", answered,
			e2e(forge.CheckFailure, 25), gate.Red, "", false, []string{chkE2E}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mustRead(t, answer(quickPR(tc.e2e, render)), tc.tg)
			wantFull(t, got, tc.verdict, tc.quick, tc.verdict == gate.Green, tc.missing...)
			if got.Wait != tc.wait {
				t.Errorf("wait = %q, want %q", got.Wait, tc.wait)
			}
		})
	}
}

// see SCENARIOS GH-123
func TestGateStoppedAttemptNeverCounts(t *testing.T) {
	ready := review(forge.CheckSuccess, 5, "")
	const e2e, lint = "e2e", "lint"
	green := ofRun(stoppedRun, run(e2e, forge.CheckSuccess, endAt+1, endAt+3))
	noStart := ofRun(stoppedRun, check("ci", forge.CheckSkipped, endAt+5))
	for name, old := range map[string]forge.Check{
		"skipped_by_the_cancel":       ofRun(stoppedRun, run("ci", forge.CheckSkipped, 12, 12)),
		"skipped_as_the_run_ended":    ofRun(stoppedRun, run("ci", forge.CheckSkipped, endAt, endAt)),
		"success":                     ofRun(stoppedRun, run("ci", forge.CheckSuccess, 8, 9)),
		"cancelled":                   ofRun(stoppedRun, run("ci", forge.CheckCancelled, 8, 12)),
		"failure":                     ofRun(stoppedRun, run("ci", forge.CheckFailure, 12, 13)),
		"without_a_start_is_unproven": noStart,
	} {
		t.Run("GH-123_a_required_check_of_the_stopped_attempt_waits_for_the_new_one/"+name, func(t *testing.T) {
			got := mustRead(t, answer(openPR(old, green, ready)), at(answeredTarget(), 30, "ci", e2e))
			if got.Verdict != gate.Pending || got.Wait != gate.WaitChecks || !cmp.Equal([]string{"ci"}, got.Pending) {
				t.Errorf("Read = %+v, want PENDING on ci", got)
			}
		})
		t.Run("GH-123_an_unrequired_check_of_the_stopped_attempt_is_never_advisory/"+name, func(t *testing.T) {
			tg := at(answeredTarget(), 30, e2e)
			tg.AdvisoryDone = true
			got := mustRead(t, answer(openPR(old, green, ready)), tg)
			if got.Verdict != gate.Pending || len(got.Advisory) != 0 || !cmp.Equal([]string{"ci"}, got.Pending) {
				t.Errorf("Read = %+v, want PENDING on ci, not advisory", got)
			}
		})
	}
	t.Run("GH-123_a_skipped_check_of_the_new_attempt_passes", func(t *testing.T) {
		got := mustRead(t, answer(openPR(ofRun(stoppedRun, run("ci", forge.CheckSkipped, endAt+1, endAt+1)), green, ready)),
			at(answeredTarget(), 30, "ci", e2e))
		if got.Verdict != gate.Green {
			t.Errorf("Read = %+v, want GREEN", got)
		}
	})
	t.Run("GH-23_an_unrequired_pending_check_of_the_new_attempt_stays_advisory", func(t *testing.T) {
		tg := at(answeredTarget(), 30, e2e)
		tg.AdvisoryDone = true
		got := mustRead(t, answer(openPR(ofRun(stoppedRun, run(lint, forge.CheckPending, endAt+1, endAt+1)), green, ready)), tg)
		if got.Verdict != gate.Green || !cmp.Equal([]string{lint}, got.Advisory) {
			t.Errorf("Read = %+v, want GREEN with lint advisory", got)
		}
	})
	t.Run("GH-123_a_run_that_was_not_rerun_keeps_its_red", func(t *testing.T) {
		tg := answeredTarget()
		tg.Stopped[0].Rerun, tg.Stopped[0].Ended = nil, time.Time{}
		got := mustRead(t, answer(openPR(ofRun(stoppedRun, run("ci", forge.CheckFailure, 8, 12)), ready)), tg)
		if got.Verdict != gate.Red || got.Cause != gate.CauseCI {
			t.Errorf("Read = %+v, want the CI red", got)
		}
	})
	t.Run("GH-123_a_full_check_of_the_stopped_attempt_proves_nothing", func(t *testing.T) {
		tg := fullTarget()
		tg.Stopped = answeredTarget().Stopped
		got := mustRead(t, answer(quickPR(ofRun(stoppedRun, run(chkE2E, forge.CheckSuccess, 8, 9)),
			check(chkRender, forge.CheckSuccess, 2))), tg)
		wantFull(t, got, gate.Pending, true, false, chkE2E)
	})
}

// see SCENARIOS GH-114, GH-123
func TestGateStoppedCINeverHoldsAnImpostor(t *testing.T) {
	const fake = gate.OwnPrefix + "scope"
	for name, tg := range map[string]gate.Target{"before_the_rerun": stoppedTarget(), "after_the_rerun": answeredTarget()} {
		t.Run("GH-123_a_check_run_named_like_a_fanin_status_in_a_stopped_run_is_red/"+name, func(t *testing.T) {
			c := ofRun(stoppedRun, run(fake, forge.CheckSuccess, 11, 12))
			c.CheckRun = true
			got := mustRead(t, answer(openPR(c, check("ci", forge.CheckSuccess, 5), review(forge.CheckSuccess, 5, ""))), tg)
			if got.Verdict != gate.Red || got.Cause != gate.CauseCI || !strings.Contains(strings.Join(got.Reasons, " "), fake+gate.ImpostorNote) {
				t.Errorf("Read = %+v, want a CI red that names %s", got, fake)
			}
		})
	}
}

// see SCENARIOS GH-91, GH-124
func TestGateTimeoutBeforeTheStopIsNoLeftover(t *testing.T) {
	const e2e, lint = "e2e", "lint"
	tg := stoppedTarget()
	tg.EarlierReds = []gate.EarlierRed{{Head: headSHA, At: start.Add(5 * time.Minute)}}
	timedOut := ofRun(stoppedRun, run(e2e, forge.CheckCancelled, 1, stopMinute-2))
	for name, last := range map[string]forge.Check{
		"beside_a_stale_red_of_another_run": ofRun(otherRun, run(lint, forge.CheckFailure, 1, 3)),
		"after_that_red_was_replaced":       ofRun(otherRun, run(lint, forge.CheckSuccess, 12, 13)),
	} {
		t.Run("GH-124_a_job_that_timed_out_before_the_stop_is_red_and_awaits_no_rerun/"+name, func(t *testing.T) {
			got := mustRead(t, answer(openPR(timedOut, last, review(forge.CheckSuccess, 5, ""))), tg)
			if got.Verdict != gate.Red || got.Cause != gate.CauseCI || !strings.Contains(strings.Join(got.Reasons, " "), e2e+" cancelled") {
				t.Errorf("Read = %+v, want the CI red of %s", got, e2e)
			}
		})
	}
}
