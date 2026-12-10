package gate_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const (
	ciCheck     = "ci"
	deployCheck = "deploy"
	buildCheck  = "build"
)

// see SCENARIOS GH-22
func TestQueuedRunningAndRequired(t *testing.T) {
	ci := check(ciCheck, forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 1, "")
	jobs := func(count int, age time.Duration) gate.Jobs { return gate.Jobs{Count: count, Oldest: age} }
	phases := func(w gate.Wait, q, r gate.Jobs, unposted ...string) gate.Result {
		res := pendingFor(w)
		res.Queued, res.Running, res.Unposted = q, r, unposted
		return res
	}
	tests := []struct {
		name   string
		checks []forge.Check
		minute int
		req    []string
		want   gate.Result
	}{
		{"GH-22_queued_only_waits_on_a_runner_with_its_age",
			[]forge.Check{ci, queuedCheck(buildCheck, 2), queuedCheck("lint", 5)}, 12, nil,
			phases(gate.WaitQueued, jobs(2, 10*time.Minute), jobs(0, 0))},
		{"GH-22_running_only_reports_the_oldest_running_job",
			[]forge.Check{ci, check(buildCheck, forge.CheckPending, 4), check("lint", forge.CheckPending, 9)}, 12, nil,
			phases(gate.WaitChecks, jobs(0, 0), jobs(2, 8*time.Minute))},
		{"GH-22_queued_next_to_running_reports_both",
			[]forge.Check{ci, queuedCheck(buildCheck, 2), check("lint", forge.CheckPending, 9)}, 12, nil,
			phases(gate.WaitChecks, jobs(1, 10*time.Minute), jobs(1, 3*time.Minute))},
		{"GH-22_a_queued_check_without_a_time_has_no_age",
			[]forge.Check{ci, {Name: buildCheck, State: forge.CheckPending, Queued: true}}, 12, nil,
			phases(gate.WaitQueued, jobs(1, 0), jobs(0, 0))},
		{"GH-22_a_required_check_that_never_started_is_named",
			[]forge.Check{ci}, 3, []string{ciCheck, deployCheck}, requiredFor(deployCheck)},
		{"GH-22_a_required_check_is_named_next_to_a_running_one",
			[]forge.Check{ci, check(buildCheck, forge.CheckPending, 1)}, 3, []string{deployCheck, buildCheck},
			phases(gate.WaitChecks, jobs(0, 0), jobs(1, 2*time.Minute), deployCheck)},
		{"GH-22_required_checks_that_are_all_posted_change_nothing",
			[]forge.Check{ci, check(deployCheck, forge.CheckSuccess, 1)}, 3, []string{ciCheck, deployCheck}, gate.Result{}},
	}
	for _, kind := range []struct {
		name   string
		target func() gate.Target
	}{{"github", githubTarget}, {"gitea", giteaTarget}} {
		isGitHub := kind.name == "github"
		for _, tc := range tests {
			t.Run(kind.name+"_"+tc.name, func(t *testing.T) {
				checks := tc.checks
				if isGitHub {
					checks = append(append([]forge.Check{}, checks...), ready)
				}
				f := answer(openPR(checks...))
				f.files = []string{mainGo}
				got := mustRead(t, f, at(kind.target(), tc.minute, tc.req...))
				if tc.want.Verdict == "" {
					if !got.Verdict.IsGreen() {
						t.Fatalf("verdict %s, want GREEN", got)
					}
					return
				}
				want := tc.want
				if isGitHub && want.Wait == gate.WaitRequired {
					want.Head = headSHA
				}
				got.Pending = nil // the names are covered by TestPendingChecksAreNamed
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("Read (-want +got):\n%s", diff)
				}
			})
		}
	}
}

// see SCENARIOS GH-22
func TestPendingStringShowsPhases(t *testing.T) {
	res := pendingFor(gate.WaitChecks)
	res.Queued = gate.Jobs{Count: 2, Oldest: 12 * time.Minute}
	res.Running = gate.Jobs{Count: 1, Oldest: 3 * time.Minute}
	want := "PENDING: checks running; queued 2, oldest 12m0s; running 1, oldest 3m0s"
	if got := res.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

// see SCENARIOS GH-22
func TestRequiredCheckNeverStartsIsRed(t *testing.T) {
	t.Run("GH-22_github_names_the_check_after_the_waits", func(t *testing.T) {
		pr := pendingPR(check(ciCheck, forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, ""))
		tg := at(githubTarget(), 0, deployCheck)
		step, _ := drive(t, answer(pr), limits(), tg)
		want := redFor(gate.CauseNeverStarted, "required check deploy never started on "+headSHA)
		want.Head = headSHA
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
	})
	t.Run("GH-22_gitea_names_the_check_after_the_polls", func(t *testing.T) {
		pr := pendingPR(check(ciCheck, forge.CheckSuccess, 0))
		tg := at(giteaTarget(), 0, ciCheck, deployCheck)
		step, armed := drive(t, answer(pr), limits(), tg)
		want := redFor(gate.CauseUnposted, "required check deploy never posted after 40 polls")
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
		if diff := cmp.Diff(repeat(40, pollTimer), kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-22_a_queued_job_that_never_gets_a_runner_is_a_timeout_that_says_queued", func(t *testing.T) {
		pr := pendingPR(queuedCheck(buildCheck, 0))
		step, _ := drive(t, answer(pr), limits(), giteaTarget())
		want := redFor(gate.CauseTimeout, "still checks queued after 40 polls")
		if diff := cmp.Diff(want, step.Result); diff != "" {
			t.Fatalf("final (-want +got):\n%s", diff)
		}
	})
}
