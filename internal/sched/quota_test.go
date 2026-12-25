package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/store"
)

// quotaWait is how far off the scripted notices put the reset.
const quotaWait = 2 * time.Hour

// quotaNoticeAt is the legacy notice with its reset as epoch seconds.
func quotaNoticeAt(until time.Time) string {
	return fmt.Sprintf("Claude AI usage limit reached|%d", until.Unix())
}

// limitedIdle is an idle event whose pane shows the usage-limit notice with its reset.
func limitedIdle(until time.Time) runtime.RunEvent {
	n := quotaNoticeAt(until)
	return runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: n, Tail: "⏺ working\n" + n, Quota: n}
}

func TestQuotaHoldsTheRun(t *testing.T) {
	parallel(t)
	t.Run("GH-65_idle_with_the_usage_limit_notice_holds_the_run_without_a_ladder_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		until := h.clk.Now().Add(quotaWait)
		h.send(run.Worker.Agent, limitedIdle(until))
		want := []string{quota.Describe(quota.KindClaude, until)}
		if got := h.events("a1", model.EventModelQuotaLimited); !cmp.Equal(got, want) {
			t.Errorf("model_quota_limited = %q, want %q", got, want)
		}
		if got := h.timers("a1")[TimerQuotaResume]; !got.Equal(until) {
			t.Errorf("quota_resume due %v, want %v", got, until)
		}
		// Past stall_after and worker_timeout, still inside the backoff: no step of any ladder.
		for range 7 {
			h.advance(stallAfter)
		}
		h.send(run.Worker.Agent, quietStall(""))
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts during the hold = %q, want none", got)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
		if got := len(h.runs("a1")); got != 1 {
			t.Errorf("runs = %d, want no handover", got)
		}
		if b := h.run(run.ID).Budget; b != (model.Budget{}) {
			t.Errorf("budget = %+v, want no ladder count", b)
		}
	})

	t.Run("GH-65_idle_without_the_notice_climbs_the_silent_stop_ladder", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: "all done",
			Tail: "⏺ all done"})
		got := h.nudged(run.Worker.Agent, 1)
		if want := []string{nudgeText(t, prompt.NudgeContinue)}; !cmp.Equal(got, want) {
			t.Errorf("prompts = %q, want the continue nudge", got)
		}
		if got := h.events("a1", model.EventModelQuotaLimited); len(got) != 0 {
			t.Errorf("model_quota_limited = %q, want none", got)
		}
		if got := h.timers("a1"); !got[TimerQuotaResume].IsZero() {
			t.Errorf("timers = %v, want no quota_resume", got)
		}
	})
}

func TestQuotaBackoffHoldsTheDaemon(t *testing.T) {
	parallel(t)
	t.Run("GH-66_no_new_run_and_no_stall_nudge_while_the_backoff_lasts", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel = 3
		h := newHarness(t, cfg)
		h.start()
		a1 := h.startOwner("a1")
		a2 := h.startOwner("a2")
		until := h.clk.Now().Add(quotaWait)
		h.send(a1.Worker.Agent, limitedIdle(until))
		h.send(a2.Worker.Agent, quietStall("waiting"))
		h.addTask(ownerTask("a3"))
		h.advance(stallAfter)
		if got := h.runs("a3"); len(got) != 0 {
			t.Errorf("runs of a3 = %d, want none during the backoff", len(got))
		}
		if got := h.rt.sent(a2.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts to a2 = %q, want no stall nudge", got)
		}
		if got := h.run(a2.ID); got.Budget.Stalls != 0 || got.State != model.RunWorking {
			t.Errorf("a2 = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}

		h.clk.Advance(until.Sub(h.clk.Now()))
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		resumed := []string{nudgeText(t, prompt.NudgeQuotaResumed)}
		for _, r := range []model.Run{a1, a2} {
			if got := h.nudged(r.Worker.Agent, 1); !cmp.Equal(got, resumed) {
				t.Errorf("prompts to %s = %q, want one resume nudge", r.Worker.Agent, got)
			}
		}
	})
}

func TestQuotaDefersNudges(t *testing.T) {
	parallel(t)
	t.Run("GH-66_a_fix_round_due_during_the_backoff_is_sent_and_counted_at_the_reset", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.start()
		run := r.startPR("a1", "")
		r.send(run.Worker.Agent, limitedIdle(r.clk.Now().Add(quotaWait)))
		r.report(run, donePR)
		r.until(r.logged(QuotaNudgeDeferred))
		r.quiet()
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts during the backoff = %q, want none", got)
		}
		if got := r.run(run.ID).Budget.FixRounds; got != 0 {
			t.Errorf("fix rounds during the backoff = %d, want none spent", got)
		}
		r.clk.Advance(quotaWait)
		if text := r.nudgedWith(run, 1); !strings.Contains(text, "#42 RED") {
			t.Errorf("prompt at the reset = %q, want the deferred fix nudge", text)
		}
		r.quiet()
		if got := r.run(run.ID).Budget.FixRounds; got != 1 {
			t.Errorf("fix rounds = %d, want the round counted at the reset", got)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 1 {
			t.Errorf("prompts = %q, want the fix nudge in place of the resume nudge", got)
		}
	})
}

func TestQuotaReset(t *testing.T) {
	parallel(t)
	t.Run("GH-67_the_reset_resumes_the_run_and_a_new_notice_extends_the_backoff", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		agent := run.Worker.Agent
		first := h.clk.Now().Add(quotaWait)
		h.send(agent, limitedIdle(first))
		h.clk.Advance(quotaWait)
		got := h.nudged(agent, 1)
		if want := []string{nudgeText(t, prompt.NudgeQuotaResumed)}; !cmp.Equal(got, want) {
			t.Errorf("prompts = %q, want the resume nudge", got)
		}
		h.quiet()
		if due := h.timers("a1")[TimerStall]; !due.Equal(h.clk.Now().Add(stallAfter)) {
			t.Errorf("stall due %v, want a fresh window to %v", due, h.clk.Now().Add(stallAfter))
		}
		second := h.clk.Now().Add(quotaWait)
		h.send(agent, limitedIdle(second))
		if got := h.rt.sent(agent); len(got) != 1 {
			t.Errorf("prompts = %q, want no ladder step on the second notice", got)
		}
		if due := h.timers("a1")[TimerQuotaResume]; !due.Equal(second) {
			t.Errorf("quota_resume due %v, want the extended reset %v", due, second)
		}
		if b := h.run(run.ID).Budget; b.ContinueNudges != 0 || b.FooterWaits != 0 {
			t.Errorf("budget = %+v, want no ladder count", b)
		}
		h.noBackground()
		if got := h.nt.sent(); len(got) != 1 {
			t.Errorf("notes = %d, want one per backoff episode", len(got))
		}
	})
}

func TestQuotaExtendedReset(t *testing.T) {
	parallel(t)
	t.Run("GH-67_a_resume_timer_waits_while_an_extended_backoff_lasts", func(t *testing.T) {
		cfg := testConfig()
		h := newHarness(t, cfg)
		h.start()
		a1 := h.startOwner("a1")
		a2 := h.startOwner("a2")
		first := h.clk.Now().Add(quotaWait)
		h.send(a1.Worker.Agent, limitedIdle(first))
		h.send(a2.Worker.Agent, limitedIdle(first.Add(quotaWait)))
		h.advance(quotaWait)
		if got := h.rt.sent(a1.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts at the first reset = %q, want none while the backoff lasts", got)
		}
		h.clk.Advance(quotaWait)
		for _, r := range []model.Run{a1, a2} {
			if got := h.nudged(r.Worker.Agent, 1); len(got) != 1 {
				t.Errorf("prompts to %s = %q, want one resume nudge", r.Worker.Agent, got)
			}
		}
	})
}

func TestQuotaAgents(t *testing.T) {
	parallel(t)
	t.Run("GH-68_a_review_run_on_the_usage_limit_counts_no_attempt_and_retries_at_the_reset", func(t *testing.T) {
		posts := []forge.PR{}
		for range ReviewAttempts {
			posts = append(posts, forge.PR{})
		}
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), append(posts, greenAt(headFirst))...)
		r.withOwner()
		for range ReviewAttempts {
			rv.errs = append(rv.errs, fmt.Errorf("review: %w", &quota.LimitedError{Notice: "usage limit reached"}))
		}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		for i := 1; i <= ReviewAttempts; i++ {
			r.until(func() bool { return len(r.events("a1", model.EventModelQuotaLimited)) == i })
			r.advance(quota.DefaultWait)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
		if got := r.stats.QuotaLimits(); got != 1 {
			t.Errorf("quota backoffs = %d, want one episode", got)
		}
	})
}

// untilResetArmed waits until the scheduler has re-armed the gate retry of task id at the quota reset, past the
// fixed retry interval, so a clock jump never lands while the scheduler is still handling the limited run.
func (r *mergeRig) untilResetArmed(id model.TaskID) {
	r.t.Helper()
	r.until(func() bool {
		due, ok := r.timers(id)[gate.TimerRetry]
		return ok && due.After(r.clk.Now().Add(gate.RetryInterval))
	})
}

// limitedErr is a claude -p run that stopped on the usage limit.
func limitedErr() error {
	return fmt.Errorf("agent: %w", &quota.LimitedError{Notice: "5-hour limit reached ∙ resets 3pm"})
}

func TestQuotaVerifyAndArbiter(t *testing.T) {
	parallel(t)
	t.Run("GH-68_a_verify_run_on_the_usage_limit_counts_no_attempt", func(t *testing.T) {
		r, v, _ := verifyRig(t, noVerifyPR(headFirst))
		r.withOwner()
		for range VerifyAttempts {
			v.errs = append(v.errs, limitedErr())
		}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		for i := 1; i <= VerifyAttempts; i++ {
			r.until(func() bool { return len(r.events("a1", model.EventModelQuotaLimited)) == i })
			r.untilResetArmed("a1")
			r.advance(quota.MaxWait)
		}
		r.quiet()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want gating without a question", got)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
	})

	t.Run("GH-68_an_escalated_arbiter_run_on_the_usage_limit_asks_no_owner", func(t *testing.T) {
		ar := &fakeArbiter{err: limitedErr()}
		r := arbiterRig(t, "decide", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(func() bool { return len(r.events("a1", model.EventModelQuotaLimited)) > 0 })
		r.quiet()
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s, want no question for a usage limit", got)
		}
	})
}

func TestQuotaDefersTheReview(t *testing.T) {
	parallel(t)
	t.Run("GH-66_no_review_starts_while_the_backoff_lasts", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.start()
		run := r.startPR("a1", "")
		until := r.clk.Now().Add(quotaWait)
		r.send(run.Worker.Agent, limitedIdle(until))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskGating))
		// The gate turn runs off the loop: wait for the deferral itself, so the reset never comes first.
		r.until(r.armedAt("a1", gate.TimerRetry, until))
		r.quiet()
		rv.mu.Lock()
		asked := len(rv.asked)
		rv.mu.Unlock()
		if asked != 0 {
			t.Errorf("reviews during the backoff = %d, want none", asked)
		}
		r.clk.Advance(quotaWait)
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

// armedAt reports whether a timer of kind for id is armed due at due; several of one kind may be armed.
func (h *harness) armedAt(id model.TaskID, kind string, due time.Time) func() bool {
	return func() bool {
		all, err := h.st.ArmedTimers(h.t.Context())
		if err != nil {
			h.t.Fatal(err)
		}
		return slices.ContainsFunc(all, func(t store.Timer) bool {
			return t.TaskID == id && t.Kind == kind && t.DueAt.Equal(due)
		})
	}
}

func TestQuotaStoreFaults(t *testing.T) {
	parallel(t)
	t.Run("GH-65_an_unwritable_hold_fails_the_step_and_the_next_timer_holds_the_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.fault("timers", "INSERT")
		h.rt.mu.Lock()
		feed := h.rt.feed(run.Worker.Agent)
		h.rt.mu.Unlock()
		ev := limitedIdle(h.clk.Now().Add(quotaWait))
		go func() { feed <- ev }()
		h.until(h.logged(stepFailed))
		h.clearFault("timers", "INSERT")
		h.advance(RetryAfter)
		h.advance(stallAfter)
		h.until(func() bool { return !h.timers("a1")[TimerQuotaResume].IsZero() })
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want none during the backoff", got)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
	})
}

func TestQuotaEventFault(t *testing.T) {
	parallel(t)
	t.Run("GH-65_an_unwritable_model_quota_limited_fails_the_step_and_the_run_stays_live", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.fault("events", "INSERT")
		h.rt.mu.Lock()
		feed := h.rt.feed(run.Worker.Agent)
		h.rt.mu.Unlock()
		ev := limitedIdle(h.clk.Now().Add(quotaWait))
		go func() { feed <- ev }()
		h.until(h.logged(stepFailed))
		h.clearFault("events", "INSERT")
		h.advance(RetryAfter)
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want none during the backoff", got)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
	})
}

func TestQuotaLeavesResultsToTheGate(t *testing.T) {
	parallel(t)
	t.Run("GH-65_a_stop_with_a_stored_result_on_the_limit_is_gated_not_held", func(t *testing.T) {
		r, run := fixRound(t)
		r.f.answer(movedPR())
		r.send(run.Worker.Agent, limitedIdle(r.clk.Now().Add(quotaWait)))
		r.verdicts(2)
		if due := r.timers("a1")[TimerQuotaResume]; !due.IsZero() {
			t.Errorf("quota_resume due %v, want the stored result gated instead", due)
		}
	})

	t.Run("GH-65_a_reported_run_on_the_limit_is_not_held", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, run.ID, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		})
		h.until(h.taskIn("a1", model.TaskGating))
		h.send(run.Worker.Agent, limitedIdle(h.clk.Now().Add(quotaWait)))
		if due := h.timers("a1")[TimerQuotaResume]; !due.IsZero() {
			t.Errorf("quota_resume due %v, want none for a reported run", due)
		}
	})
}

func TestQuotaNoteFails(t *testing.T) {
	parallel(t)
	t.Run("GH-69_a_note_that_cannot_be_sent_is_logged_and_the_hold_stands", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.nt.err = errors.New("ntfy down")
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, limitedIdle(h.clk.Now().Add(quotaWait)))
		h.untilOff(h.logged(QuotaNoteFailed))
		if due := h.timers("a1")[TimerQuotaResume]; due.IsZero() {
			t.Errorf("timers = %v, want the run held", h.timers("a1"))
		}
	})
}

func TestQuotaLaterNotice(t *testing.T) {
	parallel(t)
	t.Run("GH-67_a_later_notice_moves_the_resume_to_the_later_reset", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		first := h.clk.Now().Add(quotaWait)
		h.send(run.Worker.Agent, limitedIdle(first))
		h.send(run.Worker.Agent, limitedIdle(first.Add(time.Hour)))
		h.send(run.Worker.Agent, quietStall("still limited"))
		if due := h.timers("a1")[TimerQuotaResume]; !due.Equal(first.Add(time.Hour)) {
			t.Errorf("quota_resume due %v, want the later reset %v", due, first.Add(time.Hour))
		}
		h.advance(quotaWait)
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts at the first reset = %q, want none", got)
		}
	})
}

func TestQuotaResumeFault(t *testing.T) {
	parallel(t)
	t.Run("GH-67_an_unwritable_resume_keeps_its_timer_and_resumes_on_the_retry", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, limitedIdle(h.clk.Now().Add(quotaWait)))
		h.fault("timers", "INSERT")
		h.clk.Advance(quotaWait)
		h.until(h.logged(stepFailed))
		if due := h.timers("a1")[TimerQuotaResume]; due.IsZero() {
			t.Errorf("timers = %v, want quota_resume kept for the retry", h.timers("a1"))
		}
		h.clearFault("timers", "INSERT")
		h.clk.Advance(RetryAfter)
		if got := h.nudged(run.Worker.Agent, 1); !cmp.Equal(got, []string{nudgeText(t, prompt.NudgeQuotaResumed)}) {
			t.Errorf("prompts = %q, want the resume nudge after the retry", got)
		}
	})
}

func TestQuotaWallTime(t *testing.T) {
	parallel(t)
	t.Run("GH-65_worker_max_wall_leaves_out_the_held_time", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		agent := run.Worker.Agent
		h.send(agent, limitedIdle(h.clk.Now().Add(quotaWait)))
		h.clk.Advance(quotaWait)
		h.nudged(agent, 1)
		// Busy past worker_max_wall counted from the start, but not past it without the hold.
		for h.clk.Now().Before(run.StartedAt.Add(workerMaxWall+quotaWait/2)) && len(h.runs("a1")) == 1 {
			h.send(agent, runtime.RunEvent{Type: runtime.RunEventWorking})
			h.advance(stallAfter / 2)
		}
		if got := len(h.runs("a1")); got != 1 {
			t.Errorf("runs = %d, want no wall handover inside the held time", got)
		}
	})
}

func TestQuotaRecoversBlockedTasks(t *testing.T) {
	parallel(t)
	t.Run("GH-70_a_no_status_task_whose_tail_shows_the_limit_goes_back_to_running_on_start", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.silentStop(run)
		h.writeTail(run.ID, "⏺ working\n5-hour limit reached ∙ resets 3pm")
		h.restart()
		h.until(h.taskIn("a1", model.TaskRunning))
		if got := h.lastTaskDetail("a1"); got != QuotaRecoveredDetail {
			t.Errorf("task detail = %q, want %q", got, QuotaRecoveredDetail)
		}
		if due := h.timers("a1")[TimerQuotaResume]; due.IsZero() {
			t.Errorf("timers = %v, want a quota_resume", h.timers("a1"))
		}
	})

	t.Run("GH-70_a_no_status_task_without_the_notice_stays_blocked", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.silentStop(run)
		h.restart()
		h.quiet()
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want needs_owner", got)
		}
	})
}

func TestQuotaResetOfAnIdleTask(t *testing.T) {
	parallel(t)
	t.Run("GH-67_the_reset_sends_no_resume_nudge_to_a_task_no_longer_running", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, limitedIdle(h.clk.Now().Add(quotaWait)))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "owner hold")
		})
		h.advance(quotaWait)
		h.until(func() bool { return h.timers("a1")[TimerQuotaResume].IsZero() })
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want none for a task off running", got)
		}
	})
}

func TestQuotaHoldsTheAwait(t *testing.T) {
	parallel(t)
	t.Run("GH-65_a_held_run_drops_its_footer_await_until_the_reset", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		agent := run.Worker.Agent
		h.send(agent, footerIdle())
		due := h.timers("a1")[TimerAwait]
		if due.IsZero() {
			t.Fatalf("timers = %v, want an await", h.timers("a1"))
		}
		h.send(agent, limitedIdle(due.Add(quotaWait)))
		h.advance(due.Sub(h.clk.Now()))
		h.until(func() bool { return h.timers("a1")[TimerAwait].IsZero() })
		if got := h.rt.sent(agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no footer step while held", got)
		}
	})
}
