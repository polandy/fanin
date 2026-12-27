package sched

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

var errReviewBoom = errors.New("review: no comment")

// heldReviewRig is a gating task whose account is held until holdEnd, with a fake reviewer wired in.
func heldReviewRig(t *testing.T) (*siteRig, *fakeReviewer) {
	t.Helper()
	r := newSiteRig(t, model.TaskGating, model.RunReported, model.Result{Kind: model.ResultDonePR, PR: heldPR})
	rv := &fakeReviewer{f: r.f}
	r.s.d.Reviewer = rv
	if err := r.s.startRateHold(t.Context(), r.p, r.run, epoch.Add(resetIn)); err != nil {
		t.Fatal(err)
	}
	return r, rv
}

// startReview starts the review of head and waits until its run returned to the loop.
func (r *siteRig) startReview(t *testing.T) {
	t.Helper()
	if err := r.s.review(t.Context(), r.p, r.run, heldPR, greenPR().HeadSHA); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS GH-108
func TestReviewRateHold(t *testing.T) {
	parallel(t)
	t.Run("GH-108_no_review_starts_during_a_hold", func(t *testing.T) {
		r, rv := heldReviewRig(t)
		r.startReview(t)
		if got := r.h.timers(deferredTask)[gate.TimerRetry]; !got.Equal(epoch.Add(holdEnd)) {
			t.Fatalf("gate_retry = %v, want the end of the hold %v", got, epoch.Add(holdEnd))
		}
		if got := rv.reviewed(); len(got) != 0 {
			t.Fatalf("reviews started during the hold: %v", got)
		}
		r.h.clk.Advance(holdEnd)
		r.startReview(t)
		<-r.s.done
		if got := rv.reviewed(); len(got) != 1 {
			t.Errorf("reviews after the hold = %v, want one", got)
		}
	})

	t.Run("GH-108_a_hold_of_another_account_does_not_stop_it", func(t *testing.T) {
		r, rv := heldReviewRig(t)
		other := r.p
		other.Forge += "-other"
		if err := r.s.review(t.Context(), other, r.run, heldPR, greenPR().HeadSHA); err != nil {
			t.Fatal(err)
		}
		<-r.s.done
		if got := rv.reviewed(); len(got) != 1 {
			t.Errorf("reviews = %v, want one for the account without a hold", got)
		}
	})

	t.Run("GH-108_a_review_that_fails_on_a_rate_limit_counts_nothing", func(t *testing.T) {
		r := newSiteRig(t, model.TaskGating, model.RunReported, model.Result{Kind: model.ResultDonePR, PR: heldPR})
		for range ReviewAttempts {
			cause := fmt.Errorf("review: %w", limited(resetIn))
			if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", cause); err != nil {
				t.Fatal(err)
			}
		}
		wantNoCount(t, r)
		if evs := r.h.events(deferredTask, model.EventForgeHoldStarted); len(evs) != 1 {
			t.Errorf("hold events = %v, want one", evs)
		}
	})

	t.Run("GH-108_a_review_that_fails_for_another_reason_during_the_hold_counts_nothing", func(t *testing.T) {
		r, _ := heldReviewRig(t)
		for range ReviewAttempts {
			if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", errReviewBoom); err != nil {
				t.Fatal(err)
			}
		}
		wantNoCount(t, r)
	})

	t.Run("GH-108_after_the_hold_real_failures_count", func(t *testing.T) {
		r, _ := heldReviewRig(t)
		r.h.clk.Advance(holdEnd)
		for range ReviewAttempts {
			if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", errReviewBoom); err != nil {
				t.Fatal(err)
			}
		}
		if got := r.h.task(deferredTask).State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s after %d failures", got, model.TaskNeedsOwner, ReviewAttempts)
		}
	})

	t.Run("GH-108_a_store_error_from_the_hold_is_returned", func(t *testing.T) {
		r, _ := heldReviewRig(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.s.reviewFailed(ctx, r.p, r.run, heldPR, "h1", errReviewBoom); err == nil {
			t.Error("reviewFailed on an unreadable store = nil, want the error")
		}
	})
}

// see SCENARIOS GH-108
func TestReviewRateHoldOtherLimits(t *testing.T) {
	parallel(t)
	t.Run("GH-108_a_usage_limit_during_the_hold_opens_the_quota_backoff_and_counts_nothing", func(t *testing.T) {
		r, _ := heldReviewRig(t)
		if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", limitedErr()); err != nil {
			t.Fatal(err)
		}
		if evs := r.h.events(deferredTask, model.EventModelQuotaLimited); len(evs) != 1 {
			t.Errorf("quota events = %q, want the backoff opened once", evs)
		}
		if n := r.s.reviewFails[deferredTask].n; n != 0 {
			t.Errorf("counted attempts = %d, want 0", n)
		}
	})

	t.Run("GH-108_a_rate_limit_on_a_queued_tasks_review_starts_the_hold_and_counts_nothing", func(t *testing.T) {
		r := newSiteRig(t, model.TaskQueued, model.RunReported, model.Result{Kind: model.ResultDonePR, PR: heldPR})
		cause := fmt.Errorf("review: %w", limited(resetIn))
		if err := r.s.reviewFailed(t.Context(), r.p, r.run, heldPR, "h1", cause); err != nil {
			t.Fatal(err)
		}
		if evs := r.h.events(deferredTask, model.EventForgeHoldStarted); len(evs) != 1 {
			t.Errorf("hold events = %q, want one", evs)
		}
		if n := r.s.reviewFails[deferredTask].n; n != 0 {
			t.Errorf("counted attempts = %d, want 0", n)
		}
		if got := r.h.timers(deferredTask)[gate.TimerRetry]; !got.Equal(epoch.Add(holdEnd)) {
			t.Errorf("gate_retry = %v, want the end of the hold", got)
		}
	})
}

// see SCENARIOS GH-108
func TestFreshReviewRateHold(t *testing.T) {
	parallel(t)
	t.Run("GH-108_a_resumed_task_gets_no_worker_during_the_hold_and_its_fresh_review_runs_after_it", func(t *testing.T) {
		r, rv := freshRig(t, 2, nil)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		rv.setPosts(greenAt("h1"))
		reset := r.clk.Now().Add(resetIn)
		r.onLoop(func(ctx context.Context) {
			if err := r.s.startRateHold(ctx, r.s.projects[0], run, reset); err != nil {
				t.Error(err)
			}
		})
		r.resumeTask("a1")
		r.until(func() bool { return r.timers("a1")[gate.TimerRetry].Equal(reset.Add(gate.RateLimitMargin)) })
		r.noBackground()
		next := RunID("a1", 2)
		if _, err := r.st.Run(t.Context(), next); err == nil {
			t.Fatalf("run %s exists during the hold, want the task held for its fresh review", next)
		}
		if got := rv.reviewed(); len(got) != 1 {
			t.Fatalf("reviews during the hold = %v, want only the first", got)
		}
		r.advance(resetIn + gate.RateLimitMargin)
		r.until(r.runIn(next, model.RunWorking))
		if got := rv.reviewed(); len(got) != 2 {
			t.Errorf("reviews after the hold = %v, want the fresh review before the worker", got)
		}
	})
}

// see SCENARIOS GH-108
func TestFreshReviewHoldKeepsItsTimer(t *testing.T) {
	parallel(t)
	t.Run("GH-108_a_resume_dispatched_before_its_events_are_read_keeps_the_timer_of_the_hold", func(t *testing.T) {
		r, rv := freshRig(t, 2, nil)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		r.noBackground()
		reset := r.clk.Now().Add(resetIn)
		due := reset.Add(gate.RateLimitMargin)
		r.onLoop(func(ctx context.Context) {
			if err := r.s.startRateHold(ctx, r.s.projects[0], run, reset); err != nil {
				t.Error(err)
			}
			r.resumeTask("a1")
			if err := r.s.dispatch(ctx); err != nil {
				t.Error(err)
			}
			if got := r.timers("a1")[gate.TimerRetry]; !got.Equal(due) {
				t.Errorf("gate_retry after the dispatch = %v, want the end of the hold %v", got, due)
			}
		})
		r.noBackground()
		if got := r.timers("a1")[gate.TimerRetry]; !got.Equal(due) {
			t.Fatalf("gate_retry after the events of the resume = %v, want the end of the hold %v", got, due)
		}
		r.advance(ReconcileEvery)
		r.noBackground()
		if got := r.timers("a1")[gate.TimerRetry]; !got.Equal(due) {
			t.Fatalf("gate_retry after a reconcile pass = %v, want the end of the hold %v", got, due)
		}
		r.advance(due.Sub(r.clk.Now()))
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := rv.reviewed(); len(got) != 2 {
			t.Errorf("reviews after the hold = %v, want the fresh review before the worker", got)
		}
	})
}

// see SCENARIOS GH-108
func TestFreshReviewFailsInHold(t *testing.T) {
	parallel(t)
	t.Run("GH-108_a_fresh_review_that_fails_on_a_rate_limit_keeps_the_task_held_until_it_ran_again", func(t *testing.T) {
		r, rv := freshRig(t, 3, nil)
		rv.errs = []error{nil, fmt.Errorf("review: %w", limited(0))}
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		r.resumeTask("a1")
		r.until(r.hasEvent("a1", model.EventForgeHoldStarted))
		r.noBackground()
		next := RunID("a1", 2)
		if _, err := r.st.Run(t.Context(), next); err == nil {
			t.Fatalf("run %s exists during the hold, want the task held for its fresh review", next)
		}
		if got := rv.reviewed(); len(got) != 2 {
			t.Fatalf("reviews during the hold = %v, want the first and the failed fresh one", got)
		}
		r.advance(forge.RateLimitDefaultWait + gate.RateLimitMargin)
		r.until(r.runIn(next, model.RunWorking))
		if got := rv.reviewed(); len(got) != 3 {
			t.Errorf("reviews after the hold = %v, want the fresh review before the worker", got)
		}
	})
}

// wantNoCount checks that no failure was counted and the task still gates.
func wantNoCount(t *testing.T, r *siteRig) {
	t.Helper()
	if n := r.s.reviewFails[deferredTask].n; n != 0 {
		t.Errorf("counted attempts = %d, want 0", n)
	}
	if got := r.h.task(deferredTask).State; got != model.TaskGating {
		t.Errorf("task state = %s, want %s", got, model.TaskGating)
	}
	if got := r.h.timers(deferredTask)[gate.TimerRetry]; !got.Equal(epoch.Add(holdEnd)) {
		t.Errorf("gate_retry = %v, want the end of the hold", got)
	}
}
