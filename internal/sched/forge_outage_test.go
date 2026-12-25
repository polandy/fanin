package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/verify"
)

var (
	errOutage     = fmt.Errorf("review: comments before the run: %w", errForgeNet)
	errRealBroken = errors.New("review: no comment")
)

func agentOutageConfig() config.Config {
	c := mergeConfig()
	c.Projects[0].Gate.NetworkOutage = config.Duration(2 * time.Hour)
	return c
}

// failingStep is a gating task whose background step fails with errs in turn.
type failingStep struct {
	*mergeRig
	// calls counts the runs of the step under test.
	calls func() int
	// fails is the counted failures of the step under test.
	fails func() int
}

// The names of the steps under test.
const (
	stepReview  = "review"
	stepVerify  = "verify"
	stepCatchUp = "catch_up"
)

// failingSteps are the three background steps that wait out a forge outage.
var failingSteps = []struct {
	name string
	rig  func(t *testing.T, errs []error) failingStep
}{
	{stepReview, func(t *testing.T, errs []error) failingStep {
		r, rv := reviewRig(t, agentOutageConfig(), noReviewPR(headFirst))
		rv.errs = errs
		rv.posts = make([]forge.PR, len(errs)+1)
		rv.posts[len(errs)] = greenAt(headFirst)
		return failingStep{mergeRig: r, calls: func() int { return len(rv.askedFor()) },
			fails: func() (n int) {
				r.onLoop(func(context.Context) { n = r.s.reviewFails["a1"].n })
				return n
			}}
	}},
	{stepVerify, func(t *testing.T, errs []error) failingStep {
		r, v, rv := verifyRigWith(t, agentOutageConfig(), noVerifyPR(headFirst))
		v.errs = errs
		v.posts = make([]forge.PR, len(errs)+1)
		v.posts[len(errs)] = withVerify(noVerifyPR(headFirst), forge.CheckSuccess)
		rv.posts = []forge.PR{withVerify(greenAt(headFirst), forge.CheckSuccess)}
		return failingStep{mergeRig: r, calls: func() int { return len(v.verified()) },
			fails: func() (n int) {
				r.onLoop(func(context.Context) { n = r.s.verifyFails["a1"].n })
				return n
			}}
	}},
	{stepCatchUp, func(t *testing.T, errs []error) failingStep {
		r, _ := reviewRig(t, agentOutageConfig(), noReviewPR(headFirst), greenAt(headFirst))
		// The first Tidy call is the one before the gate.
		hy := &fakeHygiene{errs: append([]error{nil}, errs...)}
		r.hygiene = hy
		return failingStep{mergeRig: r, calls: func() int { return len(hy.tidied()) - 1 },
			fails: func() int { return 0 }}
	}},
}

// nextOutageWait waits for the n-th outage wait, checks no count was taken and advances to its retry.
func (r failingStep) nextOutageWait(n int) time.Duration {
	r.t.Helper()
	r.until(func() bool { return strings.Count(r.logs.String(), ForgeOutageRetry) >= n })
	r.noBackground()
	wait := r.timers("a1")[gate.TimerRetry].Sub(r.clk.Now())
	if got := r.fails(); got != 0 {
		r.t.Errorf("counted attempts after outage %d = %d, want 0", n, got)
	}
	if got := r.task("a1").State; got != model.TaskGating {
		r.t.Errorf("task state = %s, want %s", got, model.TaskGating)
	}
	r.advance(wait)
	return wait
}

// see SCENARIOS GH-112
func TestForgeOutageGH112(t *testing.T) {
	names := map[string]string{stepReview: "GH-112_three_reviews_failing_on_a_network_error_count_nothing",
		stepVerify: "GH-112_the_same_for_verify", stepCatchUp: "GH-112_the_same_for_the_catch_up"}
	for _, step := range failingSteps {
		t.Run(names[step.name], func(t *testing.T) {
			r := step.rig(t, []error{errOutage, errOutage, errOutage})
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			var waits []time.Duration
			for i := 1; i <= 3; i++ {
				waits = append(waits, r.nextOutageWait(i))
			}
			r.until(r.taskIn("a1", model.TaskDone))
			if want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}; !slices.Equal(waits, want) {
				t.Errorf("waits = %v, want %v", waits, want)
			}
			if n := r.questionsOf("a1"); n != 0 {
				t.Errorf("open questions = %d, want none", n)
			}
			// The merge's own post-merge hold is set and lifted; a broken gate hold would stay.
			if got := r.holds(); len(got) != 0 {
				t.Errorf("holds = %v, want none", got)
			}
		})
	}

	for _, step := range failingSteps[:2] {
		t.Run("GH-112_one_outage_then_real_failures/"+step.name, func(t *testing.T) {
			attempts := ReviewAttempts
			if step.name == stepVerify {
				attempts = VerifyAttempts
			}
			errs := []error{errOutage}
			for range attempts {
				errs = append(errs, errRealBroken)
			}
			r := step.rig(t, errs)
			r.withOwner()
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			r.nextOutageWait(1)
			for i := 1; i < attempts; i++ {
				r.until(func() bool { return r.calls() == i+1 })
				r.noBackground()
				if got := r.task("a1").State; got != model.TaskGating {
					t.Fatalf("task state after %d real failures = %s, want %s", i, got, model.TaskGating)
				}
				r.advance(gate.RetryInterval)
			}
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			if got := r.calls(); got != attempts+1 {
				t.Errorf("runs = %d, want %d: the outage and %d real failures", got, attempts+1, attempts)
			}
		})
	}

	t.Run("GH-112_a_successful_catch_up_that_starts_nothing_ends_the_outage", func(t *testing.T) {
		r, _ := reviewRig(t, agentOutageConfig(), noReviewPR(headFirst), greenAt(headFirst))
		// The first Tidy call is the one before the gate, the second the failing catch-up; the later ones conflict.
		hy := &fakeHygiene{reps: []hygiene.Report{{}}, errs: []error{errOutage}, rep: hygiene.Report{Conflict: true}}
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return strings.Contains(r.logs.String(), ForgeOutageRetry) })
		r.noBackground()
		r.advance(gate.RetryInterval)
		r.until(func() bool { return strings.Contains(r.logs.String(), ReviewCatchUpConflict) })
		r.noBackground()
		hy.mu.Lock()
		hy.errs = []error{errOutage}
		hy.mu.Unlock()
		r.advance(3 * time.Hour)
		r.until(func() bool {
			return strings.Count(r.logs.String(), ForgeOutageRetry) == 2 || r.task("a1").State == model.TaskNeedsOwner
		})
		r.noBackground()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s: the old outage is over", got, model.TaskGating)
		}
		if got := r.timers("a1")[gate.TimerRetry].Sub(r.clk.Now()); got != gate.RetryInterval {
			t.Errorf("wait = %s, want %s: a new outage starts its backoff again", got, gate.RetryInterval)
		}
	})

	t.Run("GH-112_a_successful_catch_up_keeps_the_outage_of_the_review_behind_it", func(t *testing.T) {
		r := failingSteps[0].rig(t, []error{errOutage, errOutage, errOutage})
		r.hygiene = &fakeHygiene{}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		var waits []time.Duration
		for i := 1; i <= 3; i++ {
			waits = append(waits, r.nextOutageWait(i))
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}; !slices.Equal(waits, want) {
			t.Errorf("waits = %v, want %v", waits, want)
		}
	})

	for _, step := range failingSteps[:2] {
		t.Run("GH-112_a_run_without_error_ends_the_outage/"+step.name, func(t *testing.T) {
			var r failingStep
			if step.name == stepReview {
				m, rv := reviewRig(t, agentOutageConfig(), noReviewPR(headFirst))
				rv.errs, rv.posts = []error{errOutage}, []forge.PR{{}, reviewRedPR()}
				rv.posts[1].HeadSHA = headFirst
				r = failingStep{mergeRig: m, fails: func() int { return 0 }}
			} else {
				m, v, _ := verifyRigWith(t, agentOutageConfig(), noVerifyPR(headFirst))
				v.errs = []error{errOutage}
				v.posts = []forge.PR{{}, withVerify(noVerifyPR(headFirst), forge.CheckFailure)}
				r = failingStep{mergeRig: m, fails: func() int { return 0 }}
			}
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			r.nextOutageWait(1)
			posted := ReviewPosted
			if step.name == stepVerify {
				posted = VerifyPosted
			}
			r.until(func() bool { return strings.Contains(r.logs.String(), posted) })
			var down bool
			r.onLoop(func(context.Context) { _, down = r.s.agentDown["a1"] })
			if down {
				t.Error("the outage is still open after a run without error")
			}
			// The red verdict is gated again; wait for that step, so it never races the end of the test.
			r.noBackground()
			if got := r.task("a1").State; got != model.TaskRunning {
				t.Errorf("task state = %s, want %s: the red run goes back to its worker", got, model.TaskRunning)
			}
		})
	}

	// Each case answers a network failure, then breaks the row, then meets a network failure hours later.
	between := map[string]func(*siteRig) error{
		"a_counted_failure": func(r *siteRig) error {
			return r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", review.ErrUnreadable)
		},
		"a_review_of_an_unsettled_head": func(r *siteRig) error {
			return r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", review.ErrNotSettled)
		},
		"a_rate_limited_verify": func(r *siteRig) error {
			return r.s.verifyFailed(t.Context(), r.p, r.run, heldPR, "h1", limited(resetIn))
		},
		"a_busy_verify": func(r *siteRig) error {
			return r.s.verifyFailed(t.Context(), r.p, r.run, heldPR, "h1", verify.ErrRunBusy)
		},
	}
	for name, breaks := range between {
		t.Run("GH-112_another_outcome_ends_the_outage/"+name, func(t *testing.T) {
			r := newSiteRig(t, model.TaskGating, model.RunReported, model.Result{Kind: model.ResultDonePR, PR: heldPR})
			r.p.Gate.NetworkOutage = config.Duration(2 * time.Hour)
			if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", errOutage); err != nil {
				t.Fatal(err)
			}
			if err := breaks(r); err != nil {
				t.Fatal(err)
			}
			r.h.clk.Advance(3 * time.Hour)
			if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", errOutage); err != nil {
				t.Fatal(err)
			}
			if got := r.h.task(deferredTask).State; got != model.TaskGating {
				t.Errorf("task state = %s, want %s: the old outage is over", got, model.TaskGating)
			}
		})
	}

	// The window is open, then the step behind it stops being due without a review or verify of its own.
	noLongerDue := map[string]func(*testing.T, *siteRig) error{
		"a_green_gate_read": func(t *testing.T, r *siteRig) error {
			step := gate.Step{Final: true, Result: gate.Result{Verdict: gate.Green, Head: "h1"}}
			return r.s.gated(t.Context(), r.p, r.run, r.task, gate.Target{Number: heldPR}, step, nil, nil)
		},
		"a_merged_catch_up": func(t *testing.T, r *siteRig) error {
			r.hy.rep = hygiene.Report{Merged: true, Commit: "m1"}
			return r.catchUp(t, greenPR().HeadSHA)
		},
		"a_catch_up_on_a_moved_head": func(t *testing.T, r *siteRig) error {
			return r.catchUp(t, "h1")
		},
	}
	for name, settles := range noLongerDue {
		t.Run("GH-112_a_step_no_longer_due_ends_the_outage/"+name, func(t *testing.T) {
			r := newSiteRig(t, model.TaskGating, model.RunReported, model.Result{Kind: model.ResultDonePR, PR: heldPR})
			r.p.Gate.NetworkOutage = config.Duration(2 * time.Hour)
			if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", errOutage); err != nil {
				t.Fatal(err)
			}
			if err := settles(t, r); err != nil {
				t.Fatal(err)
			}
			if _, down := r.s.agentDown[deferredTask]; down {
				t.Error("the outage is still open, want it ended")
			}
		})
	}

	t.Run("GH-112_a_new_head_starts_a_new_outage", func(t *testing.T) {
		r := newSiteRig(t, model.TaskGating, model.RunReported, model.Result{Kind: model.ResultDonePR, PR: heldPR})
		r.p.Gate.NetworkOutage = config.Duration(2 * time.Hour)
		for _, head := range []string{"h1", "h2"} {
			if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, head, errOutage); err != nil {
				t.Fatal(err)
			}
			r.h.clk.Advance(3 * time.Hour)
		}
		if got := r.h.task(deferredTask).State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s: the outage of the old head is over", got, model.TaskGating)
		}
	})

	t.Run("GH-112_a_rate_limited_verify_waits_for_the_reset_and_counts_nothing", func(t *testing.T) {
		r := newSiteRig(t, model.TaskGating, model.RunReported, model.Result{Kind: model.ResultDonePR, PR: heldPR})
		for range VerifyAttempts {
			cause := fmt.Errorf("verify: %w", limited(resetIn))
			if err := r.s.verifyFailed(t.Context(), r.p, r.run, heldPR, "h1", cause); err != nil {
				t.Fatal(err)
			}
		}
		if n := r.s.verifyFails[deferredTask].n; n != 0 {
			t.Errorf("counted attempts = %d, want 0", n)
		}
		if got := r.h.task(deferredTask).State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
		if got, want := r.h.timers(deferredTask)[gate.TimerRetry], epoch.Add(resetIn+gate.RateLimitMargin); !got.Equal(want) {
			t.Errorf("gate_retry = %v, want %v", got, want)
		}
	})

	t.Run("GH-112_a_rate_limit_is_no_outage", func(t *testing.T) {
		if forgeOutage(limited(resetIn)) {
			t.Error("forgeOutage(rate limit) = true, want false")
		}
		if !forgeOutage(errOutage) {
			t.Error("forgeOutage(network failure) = false, want true")
		}
	})
}

// catchUp runs one catch-up before a review of head, which starts nothing here.
func (r *siteRig) catchUp(t *testing.T, head string) error {
	t.Helper()
	noRun := func(context.Context, config.Project, model.Run, int, string) error { return nil }
	err := r.s.catchUpThen(t.Context(), r.p, r.run, r.task, heldPR, head, model.LeaseReview, noRun)
	if err == nil {
		r.step(t)
	}
	return err
}

// see SCENARIOS GH-113
func TestForgeOutageSpentGH113(t *testing.T) {
	for _, step := range failingSteps {
		t.Run("GH-113_the_spent_outage_asks_once_without_a_hold/"+step.name, func(t *testing.T) {
			var errs []error
			for range 30 {
				errs = append(errs, errOutage)
			}
			r := step.rig(t, errs)
			r.withOwner()
			r.start()
			run := r.startPR("a1", "")
			began := r.clk.Now()
			r.report(run, donePR)
			for i := 1; r.task("a1").State != model.TaskNeedsOwner; i++ {
				r.until(func() bool {
					return strings.Count(r.logs.String(), ForgeOutageRetry) >= i || r.task("a1").State == model.TaskNeedsOwner
				})
				if r.task("a1").State == model.TaskNeedsOwner {
					break
				}
				r.nextOutageWait(i)
			}
			if got := r.clk.Now().Sub(began); got != 2*time.Hour {
				t.Errorf("asked %s into the outage, want at the 2h bound", got)
			}
			want := ForgeOutageDetail + began.UTC().Format(forge.RateLimitClockFormat) + ": "
			if got := r.lastDetail("a1"); !strings.HasPrefix(got, want) || !strings.Contains(got, errForgeNet.Error()) {
				t.Errorf("task detail = %q, want prefix %q and the error", got, want)
			}
			if n := r.questionsOf("a1"); n != 1 {
				t.Errorf("open questions = %d, want exactly one", n)
			}
			if got := r.holdsSet(); got != 0 {
				t.Errorf("holds set = %d, want none", got)
			}
		})
	}
}
