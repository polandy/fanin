package gate_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// fullTarget is the GitHub target with e2e and render as its full checks and the clock past every check.
func fullTarget(required ...string) gate.Target {
	t := at(githubTarget(), 30, required...)
	t.FullChecks = []string{chkE2E, chkRender}
	return t
}

// quickPR is a PR whose quick check and review are green, with the further checks.
func quickPR(more ...forge.Check) forge.PR {
	return openPR(append([]forge.Check{check(ciCheck, forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, "")}, more...)...)
}

func neutral(name string) forge.Check {
	c := check(name, forge.CheckSuccess, 2)
	c.Neutral = true
	return c
}

// wantFull compares the verdict and the full-check fields of got.
func wantFull(t *testing.T, got gate.Result, v gate.Verdict, quick, all bool, missing ...string) {
	t.Helper()
	if got.Verdict != v || got.QuickGreen != quick || got.AllGreen != all {
		t.Errorf("verdict %s quick %t all %t, want %s %t %t (%s)", got.Verdict, got.QuickGreen, got.AllGreen, v, quick,
			all, got)
	}
	if diff := cmp.Diff(missing, got.FullMissing); diff != "" {
		t.Errorf("FullMissing (-want +got):\n%s", diff)
	}
}

// see SCENARIOS GH-118
func TestGH118OpenFullCheckIsQuickGreen(t *testing.T) {
	render := check(chkRender, forge.CheckSuccess, 2)
	workflow := func(name string, state forge.CheckState) forge.Check {
		c := check(chkE2E, state, 2)
		c.Workflow = name
		return c
	}
	for name, more := range map[string][]forge.Check{
		"skipped":              {check(chkE2E, forge.CheckSkipped, 2), render},
		"neutral_conclusion":   {neutral(chkE2E), render},
		"absent":               {render},
		"expected":             {expected(chkE2E), render},
		"waits_for_a_runner":   {queuedCheck(chkE2E, 2), render},
		"still_runs":           {check(chkE2E, forge.CheckPending, 2), render},
		"skipped_after_green":  {run(chkE2E, forge.CheckSuccess, 1, 2), run(chkE2E, forge.CheckSkipped, 3, 4), render},
		"one_of_two_workflows": {workflow("pr", forge.CheckSkipped), workflow("full", forge.CheckSuccess), render},
	} {
		t.Run(name, func(t *testing.T) {
			for _, required := range [][]string{nil, {ciCheck}, {ciCheck, chkE2E}} {
				tg := fullTarget(required...)
				tg.AdvisoryDone = true
				got := mustRead(t, answer(quickPR(more...)), tg)
				wantFull(t, got, gate.Pending, true, false, chkE2E)
				if got.Wait != gate.WaitFull || got.Head != headSHA || got.Unposted != nil {
					t.Errorf("wait %q head %q unposted %v, want %q on %s", got.Wait, got.Head, got.Unposted, gate.WaitFull, headSHA)
				}
				if !strings.Contains(got.String(), "full checks not green: "+chkE2E) {
					t.Errorf("String = %q, want the missing check named", got)
				}
			}
		})
	}
}

// see SCENARIOS GH-118
func TestGH118AllGreen(t *testing.T) {
	got := mustRead(t, answer(quickPR(check(chkE2E, forge.CheckSuccess, 2), check(chkRender, forge.CheckSuccess, 2))),
		fullTarget(ciCheck, chkE2E))
	wantFull(t, got, gate.Green, true, true)
	if got.Head != headSHA || got.Title != title {
		t.Errorf("green for %q %q, want %s", got.Head, got.Title, headSHA)
	}
}

// see SCENARIOS GH-118
func TestGH118NotQuickGreen(t *testing.T) {
	e2e, render := check(chkE2E, forge.CheckSuccess, 2), check(chkRender, forge.CheckSkipped, 2)
	conflict := quickPR(e2e, render)
	conflict.Mergeable = forge.MergeableConflicted
	unknown := quickPR(e2e, render)
	unknown.Mergeable = forge.MergeableUnknown
	for _, tc := range []struct {
		name    string
		pr      forge.PR
		verdict gate.Verdict
		cause   gate.Cause
		wait    gate.Wait
		missing []string
	}{
		{"failed_full_check", quickPR(check(chkE2E, forge.CheckFailure, 2), render), gate.Red, gate.CauseCI, "",
			[]string{chkE2E, chkRender}},
		{"cancelled_full_check", quickPR(check(chkE2E, forge.CheckCancelled, 2), render), gate.Red, gate.CauseCI, "",
			[]string{chkE2E, chkRender}},
		{"conflicts_with_base", conflict, gate.Red, gate.CauseConflict, "", []string{chkRender}},
		{"mergeable_unknown", unknown, gate.Pending, "", gate.WaitMergeable, []string{chkRender}},
		{"quick_check_failed", quickPR(check(chkLint, forge.CheckFailure, 2), e2e, render), gate.Red, gate.CauseCI, "",
			[]string{chkRender}},
		{"quick_check_pending", quickPR(check(chkLint, forge.CheckPending, 2), e2e, render), gate.Pending, "",
			gate.WaitChecks, []string{chkRender}},
		{"no_review", openPR(check(ciCheck, forge.CheckSuccess, 0), e2e, render), gate.Red, gate.CauseNoReview, "",
			[]string{chkRender}},
		{"review_not_ready", openPR(check(ciCheck, forge.CheckSuccess, 0), e2e, render,
			review(forge.CheckFailure, 1, "a bug")), gate.Red, gate.CauseReview, "", []string{chkRender}},
		{"no_quick_check_posted", openPR(review(forge.CheckSuccess, 1, ""), render), gate.Pending, "", gate.WaitNoChecks,
			[]string{chkE2E, chkRender}},
		{"all_full_green_review_missing", openPR(check(ciCheck, forge.CheckSuccess, 0), e2e,
			check(chkRender, forge.CheckSuccess, 2)), gate.Red, gate.CauseNoReview, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mustRead(t, answer(tc.pr), fullTarget())
			wantFull(t, got, tc.verdict, false, false, tc.missing...)
			if got.Cause != tc.cause || got.Wait != tc.wait {
				t.Errorf("cause %q wait %q, want %q %q", got.Cause, got.Wait, tc.cause, tc.wait)
			}
		})
	}
	t.Run("missing_quick_required_check_is_named_alone", func(t *testing.T) {
		got := mustRead(t, answer(quickPR(render)), fullTarget(ciCheck, chkLint, chkE2E))
		wantFull(t, got, gate.Pending, false, false, chkE2E, chkRender)
		if diff := cmp.Diff([]string{chkLint}, got.Unposted); diff != "" {
			t.Errorf("Unposted (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS GH-118
func TestGH118WithoutTheSettingNothingChanges(t *testing.T) {
	pr := quickPR(check(chkE2E, forge.CheckSkipped, 2), neutral(chkRender))
	got := mustRead(t, answer(pr), at(githubTarget(), 30))
	want := gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("result (-want +got):\n%s", diff)
	}
}

// see SCENARIOS GH-118
func TestGH118UnreadableAndGitea(t *testing.T) {
	if got, err := gate.Read(context.Background(), failing(forge.ErrUnreadable), fullTarget()); !errors.Is(err, gate.ErrUnreadable) ||
		got.QuickGreen || got.AllGreen {
		t.Errorf("unreadable PR = %+v, %v, want ErrUnreadable and no green", got, err)
	}
	tg := giteaTarget()
	tg.FullChecks = []string{chkE2E}
	if got, err := gate.Read(context.Background(), answer(quickPR()), tg); !errors.Is(err, forge.ErrInvalidRequest) ||
		got.Verdict != "" {
		t.Errorf("Gitea with full checks = %+v, %v, want ErrInvalidRequest", got, err)
	}
}

// see SCENARIOS GH-118: a guard that turns a quick green head RED takes the quick green away and keeps the missing names.
func TestGH118GuardRedIsNotQuickGreen(t *testing.T) {
	tg := fullTarget()
	tg.Series = seriesTarget(t).Series
	f := &seriesForge{fakeForge: answer(quickPR(check(chkRender, forge.CheckSuccess, 2))), added: []string{migMine},
		diff: forge.BaseDiff{Commits: 3, Added: []string{migMain}}}
	got, err := gate.Read(context.Background(), f, tg)
	if err != nil {
		t.Fatal(err)
	}
	wantFull(t, got, gate.Red, false, false, chkE2E)
	if got.Cause != gate.CauseSeries {
		t.Errorf("cause %q, want %q", got.Cause, gate.CauseSeries)
	}
}

// see SCENARIOS GH-118: a full check that never comes ends in a timeout that keeps the missing name.
func TestGH118WaitLimitIsATimeout(t *testing.T) {
	clk := clock.NewManual(start.Add(30 * time.Minute))
	lim := limits()
	lim.GitHub.MaxWaits = 1
	w := gate.NewWatcher(answer(quickPR(check(chkRender, forge.CheckSuccess, 2))), clk, lim, "p", "t-1", fullTarget(chkE2E))
	var st gate.State
	for range 200 {
		step, err := w.Turn(context.Background(), &fakeTimers{}, st)
		if err != nil {
			t.Fatal(err)
		}
		if step.Final {
			wantFull(t, step.Result, gate.Red, false, false, chkE2E)
			if step.Result.Cause != gate.CauseTimeout {
				t.Errorf("cause %q, want %q", step.Result.Cause, gate.CauseTimeout)
			}
			return
		}
		st = step.State
		clk.Advance(gate.WatchInterval)
	}
	t.Fatal("the gate never ended")
}

// see SCENARIOS GH-118: the CI red held back for a re-run keeps the missing names too.
func TestGH118HeldRedKeepsTheMissingNames(t *testing.T) {
	tg := fullTarget()
	tg.EarlierReds = []gate.EarlierRed{{Head: headSHA, At: start.Add(10 * time.Minute)}}
	got := mustRead(t, answer(quickPR(check(chkLint, forge.CheckFailure, 2))), tg)
	if got.Wait != gate.WaitRerun || got.Rerun == nil {
		t.Fatalf("result %+v, want a held red", got)
	}
	wantFull(t, *got.Rerun, gate.Red, false, false, chkE2E, chkRender)
}

// see SCENARIOS GH-119
func TestGH119FaninFullIsNoProof(t *testing.T) {
	render := check(chkRender, forge.CheckSuccess, 2)
	e2e := check(chkE2E, forge.CheckSuccess, 2)
	t.Run("its_success_proves_no_check", func(t *testing.T) {
		got := mustRead(t, answer(quickPR(render, check(gate.FullContext, forge.CheckSuccess, 3))), fullTarget())
		wantFull(t, got, gate.Pending, true, false, chkE2E)
	})
	for name, more := range map[string][]forge.Check{
		"red":      {check(gate.FullContext, forge.CheckFailure, 3)},
		"pending":  {check(gate.FullContext, forge.CheckPending, 3)},
		"expected": {expected(gate.FullContext)},
		"absent":   nil,
	} {
		t.Run(name+"_holds_nothing", func(t *testing.T) {
			got := mustRead(t, answer(quickPR(append(more, e2e, render)...)), fullTarget(ciCheck, gate.FullContext))
			wantFull(t, got, gate.Green, true, true)
		})
	}
	t.Run("it_is_no_ci_check", func(t *testing.T) {
		got := mustRead(t, answer(openPR(review(forge.CheckSuccess, 1, ""), check(gate.FullContext, forge.CheckSuccess, 3))),
			fullTarget())
		if got.Wait != gate.WaitNoChecks {
			t.Errorf("result %s, want PENDING %s", got, gate.WaitNoChecks)
		}
	})
	t.Run("without_the_setting_it_is_a_check_like_any_other", func(t *testing.T) {
		got := mustRead(t, answer(quickPR()), at(githubTarget(), 30, gate.FullContext))
		if diff := cmp.Diff([]string{gate.FullContext}, got.Unposted); diff != "" {
			t.Errorf("Unposted (-want +got):\n%s", diff)
		}
	})
}
