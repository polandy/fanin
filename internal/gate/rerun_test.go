package gate_test

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// rerunTarget has a red CI verdict on headSHA recorded at minute 10, as after a fix round.
func rerunTarget() gate.Target {
	tg := githubTarget()
	tg.EarlierReds = []gate.EarlierRed{{Head: headSHA, At: start.Add(10 * time.Minute)}}
	return tg
}

func ciRun(state forge.CheckState, minute int) forge.Check { return check("ci", state, minute) }

func rerunPR(c forge.Check) forge.PR { return openPR(c, review(forge.CheckSuccess, 1, "")) }

// see SCENARIOS GH-91
func TestGateRerunAfterFixRound(t *testing.T) {
	t.Run("GH-91_an_old_red_run_with_no_newer_run_waits_and_then_stays_red", func(t *testing.T) {
		f := &fakeForge{reads: []read{{pr: rerunPR(ciRun(forge.CheckFailure, 5))}}}
		step, armed := drive(t, f, limits(), rerunTarget())
		if !step.Final || step.Result.Verdict != gate.Red || step.Result.Cause != gate.CauseCI {
			t.Fatalf("final step %+v, want a CI RED once the deadline passed", step)
		}
		if len(armed) == 0 || armed[0].Kind != gate.TimerWait {
			t.Errorf("timers = %v, want gate_wait timers while the re-run is awaited", kinds(armed))
		}
	})

	t.Run("GH-91_an_old_red_run_then_a_pending_run_of_the_check_keeps_waiting", func(t *testing.T) {
		f := &fakeForge{reads: []read{
			{pr: rerunPR(ciRun(forge.CheckFailure, 5))},
			{pr: openPR(ciRun(forge.CheckFailure, 5), forge.Check{Name: "ci", State: forge.CheckPending,
				StartedAt: start.Add(12 * time.Minute)}, review(forge.CheckSuccess, 1, ""))},
			{pr: rerunPR(ciRun(forge.CheckSuccess, 15))},
		}}
		step, _ := drive(t, f, limits(), rerunTarget())
		if !step.Final || step.Result.Verdict != gate.Green {
			t.Fatalf("final step %+v, want GREEN from the newer run", step)
		}
		if !step.Result.RerunGreen {
			t.Errorf("RerunGreen = false, want true: the green follows an awaited re-run")
		}
	})

	t.Run("GH-91_a_newer_run_that_is_red_again_is_red_at_once", func(t *testing.T) {
		f := &fakeForge{reads: []read{{pr: rerunPR(ciRun(forge.CheckFailure, 12))}}}
		step, armed := drive(t, f, limits(), rerunTarget())
		if !step.Final || step.Result.Verdict != gate.Red || step.Result.Cause != gate.CauseCI {
			t.Fatalf("final step %+v, want a CI RED", step)
		}
		if len(armed) != 0 {
			t.Errorf("timers = %v, want none: a newer red run is not awaited", kinds(armed))
		}
	})

	t.Run("GH-91_a_red_on_another_head_is_not_awaited", func(t *testing.T) {
		tg := rerunTarget()
		tg.EarlierReds[0].Head = "other"
		f := &fakeForge{reads: []read{{pr: rerunPR(ciRun(forge.CheckFailure, 5))}}}
		step, armed := drive(t, f, limits(), tg)
		if !step.Final || step.Result.Verdict != gate.Red || len(armed) != 0 {
			t.Fatalf("final step %+v with timers %v, want an immediate RED", step, kinds(armed))
		}
	})
}
