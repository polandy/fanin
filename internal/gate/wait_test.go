package gate_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/store"
)

// maxTurns bounds a driven gate so a policy bug fails the test instead of looping.
const maxTurns = 1000

// drive turns the gate until it is final, moving the manual clock to each armed timer; it returns the final step
// and the armed timers in order.
func drive(t *testing.T, f *fakeForge, lim config.Gate, tg gate.Target) (gate.Step, []store.Timer) {
	t.Helper()
	clk := clock.NewManual(start)
	w := gate.NewWatcher(f, clk, lim, project, taskID, tg)
	timers := &fakeTimers{}
	var st gate.State
	for range maxTurns {
		step, err := w.Turn(context.Background(), timers, st)
		if err != nil {
			t.Fatalf("Turn: %v", err)
		}
		if step.Final {
			return step, timers.armed
		}
		if step.Timer.ID == "" || !step.Timer.DueAt.After(clk.Now()) {
			t.Fatalf("armed timer %+v, want an ID and a due time after %s", step.Timer, clk.Now())
		}
		clk.Advance(step.Timer.DueAt.Sub(clk.Now()))
		st = step.State
	}
	t.Fatalf("gate not final after %d turns", maxTurns)
	return gate.Step{}, nil
}

// kinds returns the kind and the gap to the previous due time of each timer.
func kinds(timers []store.Timer) []string {
	out := make([]string, 0, len(timers))
	prev := start
	for _, tm := range timers {
		out = append(out, fmt.Sprintf("%s+%s", tm.Kind, tm.DueAt.Sub(prev)))
		prev = tm.DueAt
	}
	return out
}

func repeat(n int, s string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}
	return out
}

func pendingPR(checks ...forge.Check) forge.PR { return openPR(checks...) }

func TestGateUnreachable(t *testing.T) {
	t.Run("GH-6_failed_reads_back_off_then_unreachable", func(t *testing.T) {
		f := failing(errBroken)
		step, armed := drive(t, f, limits(), githubTarget())
		if !errors.Is(step.Err, gate.ErrUnreachable) || !errors.Is(step.Err, errBroken) {
			t.Fatalf("final err = %v, want gate.ErrUnreachable wrapping the read error", step.Err)
		}
		if step.Result.Verdict != "" {
			t.Errorf("unreachable gate gave verdict %q; nobody may be nudged", step.Result.Verdict)
		}
		want := []string{"gate_retry+1m0s", "gate_retry+2m0s", "gate_retry+4m0s", "gate_retry+8m0s"}
		if diff := cmp.Diff(want, kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
		if f.prCalls != gate.MaxReadErrors {
			t.Errorf("PR reads = %d, want %d", f.prCalls, gate.MaxReadErrors)
		}
		if armed[0].Project != project || armed[0].TaskID != taskID {
			t.Errorf("timer %+v, want project %s task %s", armed[0], project, taskID)
		}
	})
	t.Run("GH-6_one_transient_error_then_success_is_green", func(t *testing.T) {
		f := &fakeForge{reads: []read{{err: forge.ErrNetwork}, {pr: openPR()}}}
		step, armed := drive(t, f, limits(), githubTarget())
		if step.Err != nil || step.Result.Verdict != gate.Green {
			t.Fatalf("final step %+v, want GREEN", step)
		}
		if diff := cmp.Diff([]string{"gate_retry+1m0s"}, kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-6_a_good_read_resets_the_errors", func(t *testing.T) {
		f := &fakeForge{reads: []read{{err: errBroken}, {err: errBroken}, {pr: openPR()}}}
		step, armed := drive(t, f, limits(), githubTarget())
		if step.Err != nil || step.Result.Verdict != gate.Green || step.State.ReadErrors != 0 {
			t.Fatalf("final step %+v, want GREEN with no read errors left", step)
		}
		if len(armed) != 2 {
			t.Errorf("timers = %v, want 2 retries", kinds(armed))
		}
	})
	t.Run("GT-6_gitea_pr_unreadable_retries_then_unreachable", func(t *testing.T) {
		step, armed := drive(t, failing(forge.ErrUnreadable), limits(), giteaTarget())
		if !errors.Is(step.Err, gate.ErrUnreachable) || len(armed) != gate.MaxReadErrors-1 {
			t.Fatalf("final err = %v after %v, want gate unreachable after 2 retries", step.Err, kinds(armed))
		}
	})
	t.Run("GT-6_invalid_target_is_final_at_once", func(t *testing.T) {
		tg := giteaTarget()
		tg.Number = 0
		step, armed := drive(t, answer(openPR()), limits(), tg)
		if !errors.Is(step.Err, forge.ErrInvalidRequest) || errors.Is(step.Err, gate.ErrUnreachable) || len(armed) != 0 {
			t.Fatalf("final err = %v after %v, want forge.ErrInvalidRequest and no timer", step.Err, kinds(armed))
		}
	})
}

func TestGitHubWaits(t *testing.T) {
	running := pendingPR(check("ci", forge.CheckPending, 0), review(forge.CheckSuccess, 1, ""))
	t.Run("GH-7_pending_waits_12_times_1800s_then_red", func(t *testing.T) {
		step, armed := drive(t, answer(running), limits(), githubTarget())
		want := redFor(gate.CauseTimeout, "still checks running after 12 waits")
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
		if diff := cmp.Diff(repeat(12*60, waitTimer), kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-20_a_required_check_never_posted_is_red_unposted_after_the_waits", func(t *testing.T) {
		pr := pendingPR(check("ci", forge.CheckSuccess, 0), expected("deploy"), review(forge.CheckSuccess, 1, ""))
		step, _ := drive(t, answer(pr), limits(), githubTarget())
		want := redFor(gate.CauseUnposted, "required check deploy never started on "+headSHA)
		want.Head = headSHA
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
	})
	t.Run("GH-20_a_running_check_next_to_an_unposted_one_still_names_the_unposted", func(t *testing.T) {
		pr := pendingPR(check("ci", forge.CheckPending, 0), expected("deploy"), expected("audit"))
		step, _ := drive(t, answer(pr), limits(), githubTarget())
		want := redFor(gate.CauseUnposted, "required checks deploy, audit never posted after 12 waits")
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
	})
	t.Run("GH-7_settled_checks_are_read_again_after_settle", func(t *testing.T) {
		f := &fakeForge{reads: []read{{pr: running}, {pr: running}, {pr: openPR()}}}
		step, armed := drive(t, f, limits(), githubTarget())
		if step.Result.Verdict != gate.Green || f.prCalls != 4 || step.State.Waits != 1 {
			t.Fatalf("final %+v after %d reads, want GREEN after 4 reads in 1 wait", step.Result, f.prCalls)
		}
		want := []string{waitTimer, waitTimer, "gate_settle+20s"}
		if diff := cmp.Diff(want, kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-7_checks_green_mid_wait_are_read_within_the_watch_interval_not_the_watch_timeout", func(t *testing.T) {
		unknown := openPR()
		unknown.Mergeable = forge.MergeableUnknown
		f := &fakeForge{reads: []read{{pr: running}, {pr: running}, {pr: unknown}, {pr: openPR()}}}
		step, armed := drive(t, f, limits(), githubTarget())
		if step.Result.Verdict != gate.Green || step.State.Waits != 1 {
			t.Fatalf("final %+v state %+v, want GREEN within 1 wait", step.Result, step.State)
		}
		want := []string{waitTimer, waitTimer, waitTimer, "gate_settle+20s"}
		if diff := cmp.Diff(want, kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
		if done := armed[len(armed)-1].DueAt.Sub(start); done > 3*gate.WatchInterval+20*time.Second {
			t.Errorf("green read %s after the first PENDING, want it within %s", done, 3*gate.WatchInterval+20*time.Second)
		}
	})
	t.Run("GH-7_a_wait_that_runs_out_opens_the_next_within_the_same_total", func(t *testing.T) {
		step, armed := drive(t, answer(running), limits(), githubTarget())
		if step.Result.Verdict != gate.Red || step.State.Waits != 12 {
			t.Fatalf("final %+v state %+v, want RED after 12 waits", step.Result, step.State)
		}
		if total := armed[len(armed)-1].DueAt.Sub(start); total != 12*30*time.Minute {
			t.Errorf("last read %s after the first PENDING, want 12 waits of 30m", total)
		}
	})
	t.Run("GH-7_green_at_once_needs_no_settle", func(t *testing.T) {
		step, armed := drive(t, answer(openPR()), limits(), githubTarget())
		if step.Result.Verdict != gate.Green || len(armed) != 0 {
			t.Fatalf("final %+v with timers %v, want GREEN and no timer", step.Result, kinds(armed))
		}
	})
	t.Run("GH-57_network_failures_while_waiting_use_no_wait_and_back_off_capped", func(t *testing.T) {
		reads := []read{{pr: running}}
		for range 8 {
			reads = append(reads, read{err: forge.ErrNetwork})
		}
		f := &fakeForge{reads: append(reads, read{pr: openPR()})}
		step, armed := drive(t, f, limits(), githubTarget())
		if step.Err != nil || step.Result.Verdict != gate.Green || step.State.Waits != 1 {
			t.Fatalf("final %+v state %+v err %v, want GREEN after 1 wait", step.Result, step.State, step.Err)
		}
		want := []string{waitTimer, "gate_retry+1m0s", "gate_retry+2m0s", "gate_retry+4m0s", "gate_retry+8m0s",
			"gate_retry+10m0s", "gate_retry+10m0s", "gate_retry+10m0s", "gate_retry+10m0s", "gate_settle+20s"}
		if diff := cmp.Diff(want, kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
		if step.State.NetworkFailures != 0 || !step.State.OutageSince.IsZero() {
			t.Errorf("state %+v, want the outage cleared by the good read", step.State)
		}
	})
	t.Run("GH-57_network_failures_before_any_wait_keep_gating_past_the_read_errors", func(t *testing.T) {
		var reads []read
		for range gate.MaxReadErrors + 3 {
			reads = append(reads, read{err: forge.ErrNetwork})
		}
		f := &fakeForge{reads: append(reads, read{pr: openPR()})}
		step, armed := drive(t, f, limits(), githubTarget())
		if step.Err != nil || step.Result.Verdict != gate.Green {
			t.Fatalf("final %+v err %v, want GREEN", step.Result, step.Err)
		}
		if len(armed) != gate.MaxReadErrors+3 {
			t.Errorf("timers = %v, want one retry per network failure", kinds(armed))
		}
	})
	t.Run("GH-57_an_outage_past_the_bound_is_unreachable_at_the_bound", func(t *testing.T) {
		f := &fakeForge{reads: []read{{pr: running}, {err: forge.ErrNetwork}}}
		step, armed := drive(t, f, limits(), githubTarget())
		if !errors.Is(step.Err, gate.ErrUnreachable) || !errors.Is(step.Err, forge.ErrNetwork) {
			t.Fatalf("final err = %v, want gate unreachable wrapping forge.ErrNetwork", step.Err)
		}
		outage := armed[len(armed)-1].DueAt.Sub(armed[0].DueAt)
		if outage != 2*time.Hour {
			t.Errorf("last read %s after the first failure, want the 2h bound", outage)
		}
		if step.State.Waits != 1 {
			t.Errorf("state %+v, want 1 wait", step.State)
		}
	})
	t.Run("GH-57_the_bound_comes_from_config", func(t *testing.T) {
		lim := limits()
		lim.NetworkOutage = config.Duration(5 * time.Minute)
		step, armed := drive(t, failing(forge.ErrNetwork), lim, githubTarget())
		if !errors.Is(step.Err, gate.ErrUnreachable) {
			t.Fatalf("final err = %v, want gate unreachable", step.Err)
		}
		want := []string{"gate_retry+1m0s", "gate_retry+2m0s", "gate_retry+2m0s"}
		if diff := cmp.Diff(want, kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-57_an_auth_or_not_found_error_is_final_at_once", func(t *testing.T) {
		for _, cause := range []error{forge.ErrAuth, forge.ErrNotFound} {
			step, armed := drive(t, failing(cause), limits(), githubTarget())
			if !errors.Is(step.Err, cause) || errors.Is(step.Err, gate.ErrUnreachable) || len(armed) != 0 {
				t.Errorf("%v: final err = %v after %v, want the cause at once and no timer", cause, step.Err, kinds(armed))
			}
		}
	})
	t.Run("GH-7_limits_come_from_config", func(t *testing.T) {
		cfg, err := config.Load("../../config/examples")
		if err != nil {
			t.Fatal(err)
		}
		alpha, ok := cfg.Project("alpha")
		if !ok {
			t.Fatal("example config has no project alpha")
		}
		if diff := cmp.Diff(limits(), alpha.Gate); diff != "" {
			t.Fatalf("schema defaults of the gate (-want +got):\n%s", diff)
		}
		lim := alpha.Gate
		lim.GitHub.MaxWaits, lim.GitHub.WatchTimeout = 2, config.Duration(5*time.Minute)
		step, armed := drive(t, answer(running), lim, githubTarget())
		if diff := cmp.Diff(repeat(2*10, waitTimer), kinds(armed)); diff != "" || step.Result.Verdict != gate.Red {
			t.Errorf("final %+v, timers (-want +got):\n%s", step.Result, diff)
		}
	})
}

func TestGiteaPolls(t *testing.T) {
	t.Run("GT-4_no_status_becomes_noci_after_5_polls_at_60s", func(t *testing.T) {
		step, armed := drive(t, answer(pendingPR([]forge.Check{}...)), limits(), giteaTarget())
		want := gate.Result{Verdict: gate.NoCI, Reasons: []string{"no checks after 5 polls"}}
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
		if diff := cmp.Diff(repeat(5, pollTimer), kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
	})
	t.Run("GT-4_running_checks_are_red_after_40_polls", func(t *testing.T) {
		pr := pendingPR(check("build", forge.CheckPending, 0))
		step, armed := drive(t, answer(pr), limits(), giteaTarget())
		want := redFor(gate.CauseTimeout, "still checks running after 40 polls")
		if diff := cmp.Diff(want, step.Result); diff != "" {
			t.Fatalf("final (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(repeat(40, pollTimer), kinds(armed)); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
	})
	t.Run("GT-4_polled_until_settled", func(t *testing.T) {
		running := pendingPR(check("build", forge.CheckPending, 0))
		f := &fakeForge{reads: []read{{pr: running}, {pr: running}, {pr: openPR(check("build", forge.CheckSuccess, 3))}},
			files: []string{docFile}}
		step, armed := drive(t, f, limits(), giteaTarget())
		if step.Result.Verdict != gate.GreenDocs || len(armed) != 2 {
			t.Fatalf("final %+v after %v, want GREEN docs after 2 polls", step.Result, kinds(armed))
		}
	})
	t.Run("GT-5_conflict_ends_polling_at_once", func(t *testing.T) {
		pr := pendingPR(check("build", forge.CheckPending, 0))
		pr.Mergeable = forge.MergeableConflicted
		step, armed := drive(t, answer(pr), limits(), giteaTarget())
		if step.Result.Verdict != gate.Red || len(armed) != 0 {
			t.Fatalf("final %+v after %v, want RED with no poll", step.Result, kinds(armed))
		}
	})
}

func TestTurnArmFailure(t *testing.T) {
	w := gate.NewWatcher(answer(pendingPR([]forge.Check{}...)), clock.NewManual(start), limits(), project, taskID,
		githubTarget())
	errStore := errors.New("database is locked")
	step, err := w.Turn(context.Background(), &fakeTimers{err: errStore}, gate.State{})
	if !errors.Is(err, errStore) {
		t.Fatalf("Turn err = %v, want the store error", err)
	}
	if step.Final || step.Result.Verdict != "" {
		t.Errorf("a failed arm gave step %+v, want no verdict", step)
	}
}
