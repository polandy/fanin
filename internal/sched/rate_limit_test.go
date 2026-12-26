package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// resetIn is how long after the epoch the scripted rate limits lift.
const resetIn = 5 * time.Minute

func limited(after time.Duration) error {
	return &forge.RateLimitedError{Until: epoch.Add(after), Detail: "API rate limit already exceeded"}
}

func TestRateLimitDefersTheGate(t *testing.T) {
	parallel(t)
	t.Run("GH-35_a_rate_limited_head_read_waits_for_the_reset_without_a_question_or_a_counted_read", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		errs := make([]error, gate.MaxReadErrors+1)
		for i := range errs {
			errs[i] = limited(time.Duration(i+1) * resetIn)
		}
		prs := make([]forge.PR, len(errs)+1)
		for i := range prs {
			prs[i] = greenPR()
		}
		r.f.prs, r.f.errs = prs, errs
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		for i := range errs {
			due := epoch.Add(time.Duration(i+1)*resetIn + gate.RateLimitMargin)
			r.until(func() bool { return r.timers("a1")[TimerHeadRetry].Equal(due) })
			if got := r.task("a1").State; got == model.TaskNeedsOwner {
				t.Fatalf("task state = %s after %d rate limits, want no question", got, i+1)
			}
			if i == 0 {
				evs := r.events("a1", model.EventForgeRateLimited)
				if len(evs) != 1 || !strings.Contains(evs[0], "forge rate limited until") {
					t.Errorf("rate limit events = %v, want one naming the wait", evs)
				}
			}
			r.advance(resetIn + gate.RateLimitMargin)
		}
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task state = %s, want the gate to go on", got)
		}
	})

	t.Run("GH-35_a_rate_limited_hygiene_step_is_deferred_and_then_repaired", func(t *testing.T) {
		r := prRig(t, mergeConfig(), badHead(), badHead(), greenPR())
		hy := &fakeHygiene{errs: []error{limited(resetIn)}}
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.timers("a1")[TimerHeadRetry].Equal(epoch.Add(resetIn + gate.RateLimitMargin)) })
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Fatalf("task state = %s, want no question for a rate limit", got)
		}
		if got := len(hy.tidied()); got != 1 {
			t.Errorf("tidy calls = %d before the reset, want 1", got)
		}
		r.advance(resetIn + gate.RateLimitMargin)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(hy.tidied()); got != 2 {
			t.Errorf("tidy calls = %d, want 2: the step ran again after the reset", got)
		}
	})

	t.Run("GH-35_an_auth_failure_still_asks_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig(), badHead())
		r.hygiene = &fakeHygiene{err: forge.ErrAuth}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if evs := r.events("a1", model.EventForgeRateLimited); len(evs) != 0 {
			t.Errorf("rate limit events = %v, want none for an auth failure", evs)
		}
	})
}
