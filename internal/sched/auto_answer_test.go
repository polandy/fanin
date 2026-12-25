package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// autoGrace is the grace period of the auto answer in these tests.
const autoGrace = 5 * time.Minute

// autoHarness starts a harness whose project answers routine questions itself after autoGrace when on.
func autoHarness(t *testing.T, on bool) *harness {
	t.Helper()
	cfg := testConfig()
	cfg.Projects[0].Budgets.MaxRunsPerTask = 1
	cfg.Projects[0].AutoAnswer = nil
	cfg.Projects[0].AutoAnswerGrace = config.Duration(autoGrace)
	h := newHarness(t, cfg)
	svc := h.withOwner()
	if !on {
		ask := owner.PolicyAsk
		if err := svc.SetAutonomy(t.Context(), projAlpha, owner.AutonomyChange{Policy: &ask}); err != nil {
			t.Fatal(err)
		}
	}
	h.start()
	return h
}

// pausedWithQuestion pauses a task on its budget and returns its open stuck question.
func (h *harness) pausedWithQuestion(task model.Task) model.OwnerQuestion {
	h.t.Helper()
	h.addTask(task)
	h.until(h.runIn(RunID(task.ID, 1), model.RunWorking))
	h.pauseOnBudget(h.run(RunID(task.ID, 1)))
	return h.stuckQuestion(task.ID)
}

func TestAutoAnswer(t *testing.T) {
	parallel(t)
	t.Run("OA-23_the_recommended_option_is_applied_after_the_grace_period_and_recorded", func(t *testing.T) {
		h := autoHarness(t, true)
		q := h.retryableQuestion(ownerTask("a1"))
		h.advance(autoGrace - time.Second)
		if got := h.questionsOf("a1"); got != 1 {
			t.Fatalf("open questions before the grace period ends = %d, want 1", got)
		}
		h.advance(time.Second)
		h.until(func() bool { return len(h.events("a1", model.EventAutoAnswered)) == 1 })
		if d := cmp.Diff([]string{"auto-answered a1: resume"}, h.events("a1", model.EventAutoAnswered)); d != "" {
			t.Errorf("auto_answered events (-want +got):\n%s", d)
		}
		got, err := h.st.Question(t.Context(), q.ID)
		if err != nil || got.AnsweredBy != model.AnsweredByFanin || got.Answer != owner.StuckResume {
			t.Errorf("question = %q by %q (%v), want %q by %q", got.Answer, got.AnsweredBy, err, owner.StuckResume,
				model.AnsweredByFanin)
		}
		if h.questionsOf("a1") != 0 {
			t.Errorf("open questions = %d, want none", h.questionsOf("a1"))
		}
	})
	t.Run("OA-26_a_project_with_the_policy_off_waits_for_the_owner", func(t *testing.T) {
		h := autoHarness(t, false)
		h.retryableQuestion(ownerTask("a1"))
		h.advance(10 * autoGrace)
		if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 {
			t.Errorf("auto_answered events = %v, want none", got)
		}
		if got := h.questionsOf("a1"); got != 1 {
			t.Errorf("open questions = %d, want the stuck question", got)
		}
	})
	t.Run("OA-25_a_high_priority_task_is_answered_like_any_other", func(t *testing.T) {
		h := autoHarness(t, true)
		task := ownerTask("a1")
		task.Priority = model.PriorityHigh
		h.retryableQuestion(task)
		h.advance(autoGrace)
		h.until(func() bool { return len(h.events("a1", model.EventAutoAnswered)) == 1 })
		h.quiet()
	})
	t.Run("OA-50_a_task_waiting_on_a_hold_or_fix_is_not_answered", func(t *testing.T) {
		h := autoHarness(t, true)
		h.retryableQuestion(ownerTask("a1"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.AddSuspectWait(ctx, projAlpha, redTest, "a1")
		})
		h.retryableQuestion(ownerTask("a2"))
		h.advance(autoGrace)
		h.until(func() bool { return len(h.events("a2", model.EventAutoAnswered)) == 1 })
		h.quiet()
		if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 {
			t.Errorf("auto_answered events of a1 = %v, want none", got)
		}
		if got := h.questionsOf("a1"); got != 1 {
			t.Errorf("open questions of a1 = %d, want the stuck question", got)
		}
	})

	t.Run("OA-50_unreadable_waits_fail_the_step_and_answer_nothing", func(t *testing.T) {
		h := autoHarness(t, true)
		h.retryableQuestion(ownerTask("a1"))
		h.sqlOnLoop(`ALTER TABLE suspect_waits RENAME TO suspect_waits_gone`)
		h.clk.Advance(autoGrace)
		// The next-wake read logs the same failure before the due step runs, so each read is called here.
		var due, wake error
		h.onLoop(func(ctx context.Context) {
			due = h.s.autoAnswerDue(ctx)
			_, wake = h.s.nextAutoAnswer(ctx)
		})
		for name, err := range map[string]error{"due answer": due, "next wake": wake} {
			if err == nil || !strings.Contains(err.Error(), "read the suspect waits of a1") {
				t.Errorf("%s error = %v, want the unreadable suspect waits of a1", name, err)
			}
		}
		if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 {
			t.Errorf("auto_answered events of a1 = %v, want none while the waits are unreadable", got)
		}
	})
}

// retryableQuestion moves a running task to needs_owner on a transient cause and returns its open stuck question.
func (h *harness) retryableQuestion(task model.Task) model.OwnerQuestion {
	h.t.Helper()
	h.addTask(task)
	h.until(h.runIn(RunID(task.ID, 1), model.RunWorking))
	_, err := h.questions.AskStuckWith(h.t.Context(), task.ID, model.StopOther, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskStateCause(ctx, task.ID, model.TaskNeedsOwner, model.StopTransient, "gate: forge read failed")
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.stuckQuestion(task.ID)
}

func TestAutoAnswerNeedsChangedInput(t *testing.T) {
	parallel(t)
	t.Run("OA-25_a_spent_budget_and_a_spawn_failure_stay_open_while_a_routine_question_is_answered", func(t *testing.T) {
		h := autoHarness(t, true)
		budget := h.pausedWithQuestion(ownerTask("a1"))
		h.rt.mu.Lock()
		h.rt.startErr = errors.New("herdr: no pane")
		h.rt.mu.Unlock()
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a2", 1), model.RunFailed))
		spawn := h.stuckQuestion("a2")
		h.rt.mu.Lock()
		h.rt.startErr = nil
		h.rt.mu.Unlock()
		routine := h.retryableQuestion(ownerTask("a3"))
		for _, q := range []model.OwnerQuestion{budget, spawn} {
			if (q.Cause == model.StopTransient) || q.Options[q.Recommended].Label != owner.StuckCancel {
				t.Errorf("question of %s: retryable %v, recommends %q, want false and %q", q.TaskID, (q.Cause == model.StopTransient),
					q.Options[q.Recommended].Label, owner.StuckCancel)
			}
		}
		if routine.Cause != model.StopTransient || routine.Options[routine.Recommended].Label != owner.StuckResume {
			t.Errorf("routine question: retryable %v, recommends %q, want true and resume", (routine.Cause == model.StopTransient),
				routine.Options[routine.Recommended].Label)
		}
		h.advance(autoGrace)
		h.until(func() bool { return len(h.events("a3", model.EventAutoAnswered)) == 1 })
		h.quiet()
		for _, id := range []model.TaskID{"a1", "a2"} {
			if got := h.events(id, model.EventAutoAnswered); len(got) != 0 {
				t.Errorf("auto_answered events of %s = %v, want none", id, got)
			}
			if got := h.events(id, model.EventAutoRefused); len(got) != 1 {
				t.Errorf("auto_refused events of %s = %v, want one", id, got)
			}
			if got := h.questionsOf(id); got != 1 {
				t.Errorf("open questions of %s = %d, want the stuck question", id, got)
			}
		}
	})
}

func TestAutoRefusalUnreadableTask(t *testing.T) {
	parallel(t)
	t.Run("OA-25_an_unreadable_task_fails_the_step_and_records_no_refusal", func(t *testing.T) {
		h := autoHarness(t, true)
		h.pausedWithQuestion(ownerTask("a1"))
		h.sqlOnLoop(`ALTER TABLE tasks RENAME COLUMN title TO title_gone`)
		var err error
		h.onLoop(func(ctx context.Context) {
			clear(h.s.autoRefused)
			err = h.s.autoAnswerDue(ctx)
		})
		if err == nil || !strings.Contains(err.Error(), "record auto_refused for question") {
			t.Errorf("autoAnswerDue = %v, want the unreadable task", err)
		}
		h.sqlOnLoop(`ALTER TABLE tasks RENAME COLUMN title_gone TO title`)
	})
}

func TestAutoAnswerUnreadableSettingAU25(t *testing.T) {
	parallel(t)
	h := autoHarness(t, true)
	h.retryableQuestion(ownerTask("a1"))
	setOwner := func(value string) {
		t.Helper()
		if err := h.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: store.OwnerScopeGlobal, Key: "autonomy.policy",
				Value: value})
		}); err != nil {
			t.Fatal(err)
		}
	}
	setOwner("sometimes")
	// A held project reads no events, so the hold itself is the signal that AutoAnswer was tried and failed.
	held := func() bool { _, ok := h.last.Load().held[projAlpha]; return ok }
	h.clk.Advance(autoGrace)
	h.until(held)
	if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 || h.questionsOf("a1") != 1 {
		t.Fatalf("auto_answered = %q, open = %d; want the question left open", got, h.questionsOf("a1"))
	}
	setOwner("autopilot")
	h.clk.Advance(RetryAfter)
	h.until(func() bool { return len(h.events("a1", model.EventAutoAnswered)) == 1 })
}

func TestAutoAnswerUnreadableSettingOfAHeldProjectAU25(t *testing.T) {
	parallel(t)
	h := autoHarness(t, true)
	h.retryableQuestion(ownerTask("a1"))
	var at, kept time.Time
	var err error
	h.onLoop(func(context.Context) { h.s.errHold[projAlpha] = h.clk.Now().Add(2 * autoGrace) })
	h.clk.Advance(autoGrace)
	h.onLoop(func(ctx context.Context) {
		err = h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: store.OwnerScopeGlobal, Key: "autonomy.policy",
				Value: "sometimes"})
		})
		if err != nil {
			return
		}
		at = h.clk.Now().Add(time.Second)
		h.s.errHold[projAlpha] = at
		err = h.s.autoAnswerDue(ctx)
		kept = h.s.errHold[projAlpha]
		// The policy reads again, but the hold stands: the due question waits for the retry.
		err = errors.Join(err, h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: store.OwnerScopeGlobal, Key: "autonomy.policy",
				Value: "autopilot"})
		}), h.s.autoAnswerDue(ctx))
	})
	if err != nil || !kept.Equal(at) {
		t.Errorf("autoAnswerDue = %v, retry at %s; want no error and the retry kept at %s", err, kept, at)
	}
	if logs := h.logs.String(); !strings.Contains(logs, "the autonomy policy does not read") {
		t.Errorf("the log lacks the unreadable policy:\n%s", logs)
	}
	if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 || h.questionsOf("a1") != 1 {
		t.Errorf("auto_answered = %q, open = %d while held; want the question left open", got, h.questionsOf("a1"))
	}
}

func TestAutoAnswerEntryNotTakenOverAU22(t *testing.T) {
	parallel(t)
	cfg := testConfig()
	cfg.Projects[0].Budgets.MaxRunsPerTask = 1
	cfg.Projects[0].AutoAnswer = &config.MovedKey{Value: false}
	cfg.Projects[0].AutoAnswerGrace = config.Duration(autoGrace)
	h := newHarness(t, cfg)
	h.withOwner()
	h.start()
	h.retryableQuestion(ownerTask("a1"))
	h.advance(2 * autoGrace)
	if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 || h.questionsOf("a1") != 1 {
		t.Fatalf("auto_answered = %q, open = %d; want the question left open", got, h.questionsOf("a1"))
	}
}
