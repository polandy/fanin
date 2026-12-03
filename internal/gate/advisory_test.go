package gate_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const codeQL = "CodeQL"

// advisoryChecks is a PR whose required CI passed and whose CodeQL results check stays queued.
func advisoryChecks() []forge.Check {
	return []forge.Check{check(ciCheck, forge.CheckSuccess, 0), queuedCheck(codeQL, 1), review(forge.CheckSuccess, 2, "")}
}

// see SCENARIOS GH-23
func TestPendingChecksAreNamed(t *testing.T) {
	f := answer(openPR(check(ciCheck, forge.CheckSuccess, 0), check(buildCheck, forge.CheckPending, 1),
		queuedCheck("lint", 1), review(forge.CheckSuccess, 2, "")))
	got := mustRead(t, f, at(githubTarget(), 3))
	if diff := cmp.Diff([]string{buildCheck, "lint"}, got.Pending); diff != "" {
		t.Errorf("GH-23_pending_names (-want +got):\n%s", diff)
	}
	if s := got.String(); !strings.Contains(s, "pending: build, lint") {
		t.Errorf("GH-23_pending_names_in_wait_reason: %q, want the names", s)
	}
}

// see SCENARIOS GH-23
func TestAdvisoryCheckBlocksOnlyBriefly(t *testing.T) {
	t.Run("GH-23_unrequired_pending_check_waits_first", func(t *testing.T) {
		got := mustRead(t, answer(openPR(advisoryChecks()...)), at(githubTarget(), 5, ciCheck))
		if got.Verdict != gate.Pending || got.Wait != gate.WaitAdvisory ||
			!cmp.Equal([]string{codeQL}, got.Advisory) {
			t.Errorf("verdict %+v, want PENDING advisory naming %s", got, codeQL)
		}
	})
	t.Run("GH-23_without_required_checks_every_check_blocks", func(t *testing.T) {
		got := mustRead(t, answer(openPR(advisoryChecks()...)), at(githubTarget(), 5))
		if got.Wait != gate.WaitQueued || len(got.Advisory) != 0 {
			t.Errorf("verdict %+v, want PENDING checks queued with no advisory", got)
		}
	})
	t.Run("GH-23_after_the_advisory_wait_the_gate_goes_on_with_a_note", func(t *testing.T) {
		tg := at(githubTarget(), 5, ciCheck)
		tg.AdvisoryDone = true
		got := mustRead(t, answer(openPR(advisoryChecks()...)), tg)
		if !got.Verdict.IsGreen() || !cmp.Equal([]string{codeQL}, got.Advisory) ||
			!strings.Contains(got.String(), "advisory, not waited for: "+codeQL) {
			t.Errorf("verdict %+v (%s), want GREEN with the advisory note", got, got)
		}
	})
	t.Run("GH-23_a_required_pending_check_still_blocks_after_the_advisory_wait", func(t *testing.T) {
		checks := []forge.Check{queuedCheck(ciCheck, 0), queuedCheck(codeQL, 1), review(forge.CheckSuccess, 2, "")}
		tg := at(githubTarget(), 5, ciCheck)
		tg.AdvisoryDone = true
		got := mustRead(t, answer(openPR(checks...)), tg)
		if got.Verdict != gate.Pending || got.Wait != gate.WaitQueued || !cmp.Equal([]string{ciCheck}, got.Pending) {
			t.Errorf("verdict %+v, want PENDING queued on %s", got, ciCheck)
		}
	})
	t.Run("GH-23_a_failed_check_is_red_while_an_advisory_one_is_pending", func(t *testing.T) {
		checks := []forge.Check{check(ciCheck, forge.CheckFailure, 0), queuedCheck(codeQL, 1)}
		got := mustRead(t, answer(openPR(checks...)), at(githubTarget(), 5, ciCheck))
		if got.Verdict != gate.Red || got.Cause != gate.CauseCI {
			t.Errorf("verdict %+v, want RED ci", got)
		}
	})
}

// see SCENARIOS GH-23
func TestAdvisoryWaitIsBounded(t *testing.T) {
	lim := limits()
	t.Run("GH-23_the_gate_goes_on_after_advisory_wait_without_using_up_waits", func(t *testing.T) {
		step, armed := drive(t, answer(openPR(advisoryChecks()...)), lim, at(githubTarget(), 0, ciCheck))
		if !step.Result.Verdict.IsGreen() || !cmp.Equal([]string{codeQL}, step.Result.Advisory) {
			t.Fatalf("final %+v, want GREEN with the advisory note", step.Result)
		}
		if step.State.Waits != 0 {
			t.Errorf("Waits = %d, want 0: an advisory wait uses up none", step.State.Waits)
		}
		last := armed[len(armed)-1].DueAt.Sub(start)
		if want := lim.GitHub.AdvisoryWait.Std(); last > want || last < want-gate.WatchInterval {
			t.Errorf("last armed timer at %s, want within %s of the advisory wait %s", last, gate.WatchInterval, want)
		}
	})
	t.Run("GH-23_a_required_pending_check_still_ends_the_wait_RED", func(t *testing.T) {
		checks := []forge.Check{check(buildCheck, forge.CheckPending, 0), queuedCheck(codeQL, 0),
			review(forge.CheckSuccess, 1, "")}
		lim := lim
		lim.GitHub.MaxWaits = 1
		step, _ := drive(t, answer(openPR(checks...)), lim, at(githubTarget(), 0, buildCheck))
		if step.Result.Verdict != gate.Red || step.Result.Cause != gate.CauseTimeout {
			t.Errorf("final %+v, want RED timeout of the required check", step.Result)
		}
	})
	t.Run("GH-23_the_wait_runs_from_the_first_sighting", func(t *testing.T) {
		w := gate.NewWatcher(answer(openPR(advisoryChecks()...)), clock.NewManual(start), lim, project, taskID,
			at(githubTarget(), 0, ciCheck))
		st := gate.State{AdvisorySince: start.Add(-lim.GitHub.AdvisoryWait.Std() - time.Second)}
		step, err := w.Turn(context.Background(), &fakeTimers{}, st)
		if err != nil || !step.Final || !step.Result.Verdict.IsGreen() {
			t.Errorf("Turn = %+v, %v, want a final GREEN: the advisory wait is used up", step, err)
		}
	})
}
