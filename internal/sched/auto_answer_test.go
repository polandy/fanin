package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/decide"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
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
	cfg.Projects[0].MaxParallel = 8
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
	h.quiet() // a rig without a grace has answered it by now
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
	t.Run("OA-25_an_unreadable_task_fails_the_step_of_a_refused_question", func(t *testing.T) {
		h := autoHarness(t, true)
		h.pausedWithQuestion(ownerTask("a1"))
		h.clk.Advance(autoGrace)
		h.until(h.hasEvent("a1", model.EventAutoRefused))
		h.sqlOnLoop(`ALTER TABLE tasks RENAME COLUMN title TO title_gone`)
		var err error
		h.onLoop(func(ctx context.Context) {
			clear(h.s.autoRefused)
			// The loop's own failed pass may hold the project by now.
			delete(h.s.errHold, projAlpha)
			err = h.s.autoAnswerDue(ctx)
		})
		if err == nil || !strings.Contains(err.Error(), "auto-answer question") {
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

// limitNotes counts the notes about a limit that was hit.
func (h *harness) limitNotes() int {
	n := 0
	for _, note := range h.nt.sent() {
		if strings.HasSuffix(note.State, ":limit") {
			n++
		}
	}
	return n
}

// atTheAnswerLimit stops a task fanin already answered up to the built-in limit on a transient cause.
func (h *harness) atTheAnswerLimit(id model.TaskID) model.OwnerQuestion {
	h.t.Helper()
	return h.stoppedAfterAnswers(id, owner.BuiltinAutonomy().Limits.AnswersPerTask)
}

// stoppedAfterAnswers stops a task fanin already answered n times on a transient cause.
func (h *harness) stoppedAfterAnswers(id model.TaskID, n int) model.OwnerQuestion {
	h.t.Helper()
	h.addTask(ownerTask(id))
	h.until(h.runIn(RunID(id, 1), model.RunWorking))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for range n {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoAnswered, Project: projAlpha,
				TaskID: id}); err != nil {
				return err
			}
		}
		return nil
	})
	_, err := h.questions.AskStuckWith(h.t.Context(), id, model.StopOther, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskStateCause(ctx, id, model.TaskNeedsOwner, model.StopTransient, "gate: forge read failed")
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.stuckQuestion(id)
}

// restarted stops the loop and starts a new Scheduler and owner Service over the same store.
func (h *harness) restarted() {
	h.t.Helper()
	h.stop()
	h.reopen()
	h.withOwner()
	h.start()
}

func TestAutoAnswerCountsAfterRestartAU7(t *testing.T) {
	parallel(t)
	t.Run("AU-7_a_new_service_and_scheduler_count_the_same", func(t *testing.T) {
		h := autoHarness(t, true)
		h.atTheAnswerLimit("a1")
		h.restarted()
		h.advance(autoGrace)
		h.until(func() bool { return len(h.events("a1", model.EventAutoRefused)) == 1 })
		h.quiet()
		if got := h.events("a1", model.EventAutoAnswered); len(got) != 4 || h.questionsOf("a1") != 1 {
			t.Errorf("auto_answered = %q, open = %d; want no new answer and the question", got, h.questionsOf("a1"))
		}
	})
}

func TestOA25_a_restart_records_no_second_refusal(t *testing.T) {
	parallel(t)
	h := autoHarness(t, true)
	h.atTheAnswerLimit("a1")
	h.advance(autoGrace)
	h.until(func() bool { return h.limitNotes() == 1 })
	h.restarted()
	h.advance(autoGrace)
	h.onLoop(func(ctx context.Context) {
		if err := h.s.autoAnswerDue(ctx); err != nil {
			h.t.Error(err)
		}
		if len(h.s.autoRefused) != 1 {
			h.t.Errorf("refused in memory = %v, want the second pass to have refused it", h.s.autoRefused)
		}
	})
	if got := h.events("a1", model.EventAutoRefused); len(got) != 1 {
		t.Errorf("auto_refused = %q, want still one", got)
	}
	if h.limitNotes() != 1 {
		t.Errorf("limit notes = %d, want one across the restart", h.limitNotes())
	}
}

func TestAutoRefusalOfACauseIsRecordedOnceAU7(t *testing.T) {
	parallel(t)
	t.Run("OA-25_a_restart_records_no_second_refusal_of_a_cause", func(t *testing.T) {
		h := autoHarness(t, true)
		h.pausedWithQuestion(ownerTask("a1"))
		h.advance(autoGrace)
		h.until(func() bool { return len(h.events("a1", model.EventAutoRefused)) == 1 })
		h.restarted()
		h.onLoop(func(ctx context.Context) {
			clear(h.s.autoRefused)
			if err := h.s.autoAnswerDue(ctx); err != nil {
				h.t.Error(err)
			}
		})
		if got := h.events("a1", model.EventAutoRefused); len(got) != 1 {
			t.Errorf("auto_refused = %q, want still one", got)
		}
	})
}

func TestAutoAnswerStoredLimitAU8(t *testing.T) {
	parallel(t)
	t.Run("AU-8_the_projects_stored_limit_holds_instead_of_the_built_in_one", func(t *testing.T) {
		h := autoHarness(t, true)
		one := 1
		svc := h.questions.(*owner.Service)
		if err := svc.SetAutonomy(t.Context(), projAlpha, owner.AutonomyChange{AnswersPerTask: &one}); err != nil {
			t.Fatal(err)
		}
		h.stoppedAfterAnswers("a1", one)
		h.advance(autoGrace)
		h.until(func() bool { return len(h.events("a1", model.EventAutoRefused)) == 1 })
		h.quiet()
		if got := h.events("a1", model.EventAutoAnswered); len(got) != one || h.questionsOf("a1") != 1 {
			t.Errorf("auto_answered = %q, open = %d; want no new answer and the question", got, h.questionsOf("a1"))
		}
	})
}

// askAfterOffer switches the project to ask between the scheduler's offer and the answer.
type askAfterOffer struct {
	*owner.Service
	armed *atomic.Bool
}

func (a askAfterOffer) Autonomy(ctx context.Context, project string) (owner.Autonomy, bool, error) {
	if a.armed.CompareAndSwap(true, false) {
		ask := owner.PolicyAsk
		if err := a.SetAutonomy(ctx, project, owner.AutonomyChange{Policy: &ask}); err != nil {
			return owner.Autonomy{}, false, err
		}
	}
	return a.Service.Autonomy(ctx, project)
}

func TestAU5PolicyAskBetweenOfferAndAnswer(t *testing.T) {
	parallel(t)
	cfg := testConfig()
	cfg.Projects[0].Budgets.MaxRunsPerTask = 1
	cfg.Projects[0].AutoAnswer = nil
	cfg.Projects[0].AutoAnswerGrace = config.Duration(autoGrace)
	h := newHarness(t, cfg)
	svc := h.withOwner()
	armed := &atomic.Bool{}
	h.questions = askAfterOffer{Service: svc, armed: armed}
	h.start()
	h.retryableQuestion(ownerTask("a1"))
	armed.Store(true)
	h.advance(autoGrace)
	h.until(func() bool { return !armed.Load() })
	h.quiet()
	if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 || h.questionsOf("a1") != 1 {
		t.Fatalf("auto_answered = %v, want the question left open under ask", got)
	}
	autopilot := owner.PolicyAutopilot
	if err := svc.SetAutonomy(t.Context(), projAlpha, owner.AutonomyChange{Policy: &autopilot}); err != nil {
		t.Fatal(err)
	}
	h.advance(autoGrace)
	h.until(func() bool { return len(h.events("a1", model.EventAutoAnswered)) == 1 })
}

// see SCENARIOS AU-5
func TestAU5WorkerDecideUnderAsk(t *testing.T) {
	parallel(t)
	h := autoHarness(t, false)
	h.addTask(ownerTask("a1"))
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	run := h.run(RunID("a1", 1))
	svc, err := decide.New(decide.Deps{Runs: report.New(h.st, h.clk, nil), Store: h.st})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Decide(t.Context(), run.ID, string(run.Token), faninmcp.Decide{Question: "parse or scan?", Chosen: 1,
		Why: "matches the package", Routine: true, Options: []faninmcp.AskOption{{Label: "parse"}, {Label: "scan"}}})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	d, err := h.st.Decision(t.Context(), res.DecisionID)
	if err != nil || d.State != model.DecisionPending || d.TaskID != "a1" {
		t.Errorf("decision = %+v (%v), want a pending one of a1", d, err)
	}
}

// stuckOn moves a running task into state on cause, with a task waiting on it so the question recommends resume; a
// reported PR makes it recommend retry gate. It returns the open stuck question.
func (h *harness) stuckOn(task model.Task, state model.TaskState, cause model.StopCause, pr bool) model.OwnerQuestion {
	h.t.Helper()
	h.addTask(task)
	h.until(h.runIn(RunID(task.ID, 1), model.RunWorking))
	dependent := ownerTask("after-" + task.ID)
	dependent.After = []model.TaskID{task.ID}
	h.addTask(dependent)
	_, err := h.questions.AskStuckWith(h.t.Context(), task.ID, model.StopOther,
		func(ctx context.Context, tx *store.Tx) error {
			if pr {
				if err := tx.SetRunResult(ctx, RunID(task.ID, 1),
					model.Result{Kind: model.ResultDonePR, PR: prNumber}); err != nil {
					return err
				}
				if err := tx.SetRunState(ctx, RunID(task.ID, 1), model.RunReported, ""); err != nil {
					return err
				}
			}
			return tx.SetTaskStateCause(ctx, task.ID, state, cause, "stopped")
		})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.stuckQuestion(task.ID)
}

// see SCENARIOS AU-3
func TestAU3SchedulerAnswersEveryStuckClass(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		class   model.StopClass
		cause   model.StopCause
		state   model.TaskState
		pr      bool
		option  string
		command model.EventType
	}{
		{model.StopClassTransient, model.StopTransient, model.TaskNeedsOwner, false, owner.StuckResume, model.EventTaskResumed},
		{model.StopClassBudget, model.StopBudget, model.TaskPaused, false, owner.StuckResume, model.EventTaskResumed},
		{model.StopClassWorker, model.StopWorker, model.TaskPaused, false, owner.StuckResume, model.EventTaskResumed},
		{model.StopClassUndecided, model.StopUndecided, model.TaskNeedsOwner, false, owner.StuckResume, model.EventTaskResumed},
		{model.StopClassEnv, model.StopEnv, model.TaskPaused, false, owner.StuckResume, model.EventTaskResumed},
		{model.StopClassOwnRed, model.StopOwnRed, model.TaskPaused, false, owner.StuckResume, model.EventTaskResumed},
		{model.StopClassGate, model.StopGate, model.TaskNeedsOwner, true, owner.StuckRetryGate, model.EventGateRetried},
		{model.StopClassFailed, model.StopWorker, model.TaskFailed, false, owner.StuckResume, model.EventTaskResumed},
	} {
		t.Run(string(tc.class), func(t *testing.T) {
			h := autoHarness(t, true)
			q := h.stuckOn(ownerTask("a1"), tc.state, tc.cause, tc.pr)
			if got := q.Options[q.Recommended].Label; got != tc.option {
				t.Fatalf("recommended = %q, want %q", got, tc.option)
			}
			h.advance(autoGrace - time.Second)
			if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 {
				t.Fatalf("auto_answered before the grace period ends = %v, want none", got)
			}
			h.advance(time.Second)
			h.until(h.hasEvent("a1", model.EventAutoAnswered))
			evs, err := h.st.TaskEventsOfType(t.Context(), "a1", model.EventAutoAnswered)
			if err != nil || len(evs) != 1 || evs[0].Attrs[model.AttrClass] != string(tc.class) ||
				evs[0].Attrs[model.AttrOption] != tc.option {
				t.Errorf("auto_answered = %+v (%v), want one of class %s picking %s", evs, err, tc.class, tc.option)
			}
			if got := h.events("a1", tc.command); len(got) != 1 {
				t.Errorf("%s events = %v, want one", tc.command, got)
			}
		})
	}
}

// refusedOnce checks a refused question across a new Scheduler on the same store: one auto_refused, no second run.
func (h *harness) refusedOnce(id model.TaskID) {
	h.t.Helper()
	h.advance(autoGrace)
	h.until(h.hasEvent(id, model.EventAutoRefused))
	h.restarted()
	h.advance(autoGrace)
	h.onLoop(func(ctx context.Context) {
		if err := h.s.autoAnswerDue(ctx); err != nil {
			h.t.Error(err)
		}
	})
	h.quiet()
	if got := h.events(id, model.EventAutoRefused); len(got) != 1 {
		h.t.Errorf("auto_refused = %q, want one", got)
	}
	if runs, open := h.runs(id), h.questionsOf(id); len(runs) != 1 || open != 1 {
		h.t.Errorf("runs = %d, open questions = %d; want one run and the question", len(runs), open)
	}
}

// see SCENARIOS AU-8
func TestAU8RefusedNotOfferedAgain(t *testing.T) {
	parallel(t)
	h := autoHarness(t, true)
	h.atTheAnswerLimit("a1")
	h.refusedOnce("a1")
}

// see SCENARIOS AU-9
func TestAU9ResumedByFaninCountsTowardTheLimit(t *testing.T) {
	parallel(t)
	h := autoHarness(t, true)
	h.addTask(ownerTask("a1"))
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for range owner.BuiltinAutonomy().Limits.ResumesPerTask {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoResumed, Project: projAlpha,
				TaskID: "a1"}); err != nil {
				return err
			}
		}
		return nil
	})
	if _, err := h.questions.AskStuckWith(t.Context(), "a1", model.StopOther,
		func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskStateCause(ctx, "a1", model.TaskNeedsOwner, model.StopTransient, "forge read failed")
		}); err != nil {
		t.Fatal(err)
	}
	h.refusedOnce("a1")
}

// see SCENARIOS AU-33
func TestAU33FailedOtherCauseWaits(t *testing.T) {
	parallel(t)
	h := autoHarness(t, true)
	h.stuckOn(ownerTask("a1"), model.TaskFailed, model.StopEnv, false)
	h.stuckOn(ownerTask("a2"), model.TaskFailed, model.StopWorker, false)
	h.stuckOn(ownerTask("a3"), model.TaskFailed, model.StopTransient, false)
	h.advance(autoGrace)
	for _, id := range []model.TaskID{"a2", "a3"} {
		h.until(h.hasEvent(id, model.EventAutoAnswered))
	}
	h.until(h.hasEvent("a1", model.EventAutoRefused))
	if got := h.events("a1", model.EventAutoAnswered); len(got) != 0 || h.questionsOf("a1") != 1 {
		t.Errorf("auto_answered of a1 = %v, open = %d; want the question left open", got, h.questionsOf("a1"))
	}
}

// see SCENARIOS OA-50
func TestOA50HeldTaskSkipped(t *testing.T) {
	parallel(t)
	h := autoHarness(t, true)
	h.stuckOn(ownerTask("a1"), model.TaskPaused, model.StopBudget, false)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.AddSuspectWait(ctx, projAlpha, redTest, "a1")
	})
	h.stuckOn(ownerTask("a2"), model.TaskPaused, model.StopBudget, false)
	h.advance(autoGrace)
	h.until(h.hasEvent("a2", model.EventAutoAnswered))
	h.quiet()
	answered, refused := h.events("a1", model.EventAutoAnswered), h.events("a1", model.EventAutoRefused)
	if len(answered) != 0 || len(refused) != 0 || h.questionsOf("a1") != 1 {
		t.Errorf("a1: answered %v, refused %v, open %d; want the question untouched", answered, refused,
			h.questionsOf("a1"))
	}
}

// awaitingApproval puts task id into needs_owner with a question of kind and a task queued after it.
func (h *harness) awaitingApproval(id model.TaskID, kind model.QuestionKind, cause model.StopCause) {
	h.t.Helper()
	h.addTask(ownerTask(id))
	h.until(h.runIn(RunID(id, 1), model.RunWorking))
	dependent := ownerTask("after-" + id)
	dependent.After = []model.TaskID{id}
	h.addTask(dependent)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskStateCause(ctx, id, model.TaskNeedsOwner, cause, "waits for approval"); err != nil {
			return err
		}
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: id, Kind: kind, Cause: cause,
			Question: "approve?", Options: []model.Option{{Label: "approve"}, {Label: "reject"}}})
		return err
	})
}

// see SCENARIOS AU-26
func TestAU26OwnerKindsNeverAnswered(t *testing.T) {
	parallel(t)
	kinds := []model.QuestionKind{model.QuestionMockup, model.QuestionPlan, model.QuestionMilestone}
	for _, policy := range []owner.Policy{owner.PolicyAutopilot, owner.PolicyAsk} {
		t.Run(string(policy), func(t *testing.T) {
			cfg := testConfig()
			cfg.Projects[0].MaxParallel = 8
			cfg.Projects[0].Merge.Policy = config.MergePolicyAuto
			cfg.Projects[0].AutoAnswer = nil
			cfg.Projects[0].AutoAnswerGrace = config.Duration(autoGrace)
			h := newHarness(t, cfg)
			if err := h.withOwner().SetAutonomy(t.Context(), projAlpha, owner.AutonomyChange{Policy: &policy}); err != nil {
				t.Fatal(err)
			}
			h.start()
			for _, kind := range kinds {
				h.awaitingApproval(model.TaskID(kind), kind, model.StopApproval)
			}
			h.retryableQuestion(ownerTask("routine"))
			h.advance(autoGrace)
			if policy == owner.PolicyAutopilot {
				h.until(h.hasEvent("routine", model.EventAutoAnswered))
			}
			h.quiet()
			for _, kind := range kinds {
				id := model.TaskID(kind)
				if got := h.events(id, model.EventAutoAnswered); len(got) != 0 || h.questionsOf(id) != 1 {
					t.Errorf("%s: answered %v, open %d; want the question open", kind, got, h.questionsOf(id))
				}
				if got := h.task("after-" + id).State; got != model.TaskQueued {
					t.Errorf("after-%s = %s, want queued", kind, got)
				}
			}
		})
	}
}

// see SCENARIOS AU-27
func TestAU27GoQuestionsWait(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		// asked is the number of go questions: a release PR waits as ready for go without one.
		asked int
		rig   func(t *testing.T) *mergeRig
	}{
		{"release_PR", 0, func(t *testing.T) *mergeRig { return releaseRig(t, config.MergePolicyAuto, nil) }},
		{"guard_loosening", 1, func(t *testing.T) *mergeRig {
			r := prRig(t, mergeConfig())
			r.f.files = []string{guardedMakefile}
			r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
			r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
			return r
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.rig(t)
			r.cfg.Projects[0].AutoAnswerGrace = config.Duration(autoGrace)
			autopilot := owner.PolicyAutopilot
			if err := r.withOwner().SetAutonomy(t.Context(), projAlpha,
				owner.AutonomyChange{Policy: &autopilot}); err != nil {
				t.Fatal(err)
			}
			r.start()
			// Asked first: once a1 holds the one active PR, no further task starts.
			r.retryableQuestion(ownerTask("a2"))
			r.report(r.startPR("a1", ""), donePR)
			r.until(r.hasEvent("a1", model.EventGateVerdict))
			r.until(func() bool { return len(r.gatedQuestions()) == tc.asked })
			r.advance(time.Hour)
			r.until(r.hasEvent("a2", model.EventAutoAnswered))
			r.noMerge()
			if got := r.task("a1").State; got != model.TaskGating {
				t.Errorf("a1 = %s, want it still gating", got)
			}
			if got := r.gatedQuestions(); len(got) != tc.asked || len(r.events("a1", model.EventAutoAnswered)) != 0 {
				t.Errorf("go questions = %+v, want %d still open", got, tc.asked)
			}
		})
	}
}

// see SCENARIOS AU-28
func TestAU28PausedProjectNotResumed(t *testing.T) {
	parallel(t)
	const span = 2 * time.Hour
	h := autoHarness(t, true)
	h.retryableQuestion(ownerTask("a1"))
	a2 := ownerTask("a2")
	a2.Project, a2.Shape = projAlpha, model.ShapePR
	// On the loop: a commit between two reads of one liveness check would close the question.
	h.onLoop(func(context.Context) {
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			// In the pause's own transaction: a loop step between the two would start a2, which closes its question.
			if err := tx.CreateTask(ctx, a2); err != nil {
				return err
			}
			if _, err := tx.RequestPauseUntil(ctx, projAlpha, h.clk.Now().Add(span)); err != nil {
				return err
			}
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: "a2", Kind: model.QuestionStalled,
				Cause: model.StopProject, Question: "continue?",
				Options: []model.Option{{Label: "continue"}, {Label: "pause project"}}})
			return err
		})
	})
	paused := func() bool {
		ps, err := h.st.PausedProjects(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(ps, projAlpha)
	}
	h.advance(autoGrace)
	h.until(h.hasEvent("a1", model.EventAutoAnswered))
	h.quiet()
	if !paused() || len(h.stallQuestions()) != 1 {
		t.Fatalf("paused = %t, stall questions = %d; want still paused and the question open", paused(),
			len(h.stallQuestions()))
	}
	h.advance(span - autoGrace)
	h.until(func() bool { return !paused() })
}

// staleHost knows projAlpha alone.
type staleHost struct{ reconcileHost }

func (staleHost) project(name string) (config.Project, bool) {
	return config.Project{Name: name}, name == projAlpha
}

// staleOwner records the tasks asked to close their stale questions.
type staleOwner struct {
	Questions
	asked []model.TaskID
}

func (o *staleOwner) CloseStale(_ context.Context, id model.TaskID) (bool, error) {
	o.asked = append(o.asked, id)
	return false, nil
}

// see SCENARIOS OA-18
func TestOA18StaleQuestionsAreClosedOncePerKnownTask(t *testing.T) {
	parallel(t)
	o := &staleOwner{}
	r := newReconciler(&Deps{Owner: o}, staleHost{})
	err := r.closeUnneeded(t.Context(), []model.OwnerQuestion{
		{Project: projAlpha, TaskID: "a1"},
		{Project: projAlpha, TaskID: "a1"},
		{Project: "unconfigured", TaskID: "g1"},
		{Project: projAlpha, TaskID: "a2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]model.TaskID{"a1", "a2"}, o.asked); diff != "" {
		t.Errorf("tasks asked (-want +got):\n%s", diff)
	}
}

// see SCENARIOS AU-3, OC-65
func TestAU3StaleBlockerQuestionStaysOpenAfterALaterStop(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		stop func(r *mergeRig, rv *fakeReviewer, run model.Run)
	}{
		{"cause_other", func(r *mergeRig, _ *fakeReviewer, run model.Run) {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskStateCause(ctx, run.TaskID, model.TaskPaused, model.StopOther, "stopped")
			})
		}},
		{"spent_review_nudges", func(r *mergeRig, rv *fakeReviewer, run model.Run) {
			rv.setReadyFrom(0)
			r.f.answer(headed(reviewRedPR(), "h2"))
			r.pauseOnReview(run)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parallel(t)
			cfg := mergeConfig()
			cfg.Projects[0].AutoAnswer = nil
			cfg.Projects[0].AutoAnswerGrace = config.Duration(autoGrace)
			r, rv := blockerRigCfg(t, cfg, []model.Blocker{openBlocker("B1", model.BlockerOwnerDecision)},
				[]model.Blocker{openBlocker("B1", model.BlockerMustFix)})
			rv.facts = factBroken
			rv.setFactsNow("h1", factBroken)
			r.withOwner()
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			r.until(r.taskIn("a1", model.TaskPaused))
			r.quiet()
			rv.setReadyFrom(2)
			rv.setPosts(greenAt("h1"))
			rv.setFactsNow("h1", factOK)
			r.restart()
			next := RunID("a1", 2)
			r.until(r.runIn(next, model.RunWorking))
			tc.stop(r, rv, r.run(next))
			r.until(r.taskIn("a1", model.TaskPaused))
			r.advance(autoGrace)
			r.until(func() bool {
				return len(r.events("a1", model.EventAutoRefused))+len(r.events("a1", model.EventAutoAnswered)) > 0
			})
			if got := r.events("a1", model.EventAutoAnswered); len(got) != 0 {
				t.Errorf("auto_answered events = %q, want none", got)
			}
			if got := len(r.runs("a1")); got != 2 {
				t.Errorf("runs = %d, want 2", got)
			}
		})
	}
}

// see SCENARIOS OC-80
func TestOC80EndingReviewsLeavesOtherLeases(t *testing.T) {
	parallel(t)
	const token = "other-lease"
	kept := leased{lease: store.Lease{TaskID: "a2"}}
	host := &fakeGateHost{inflight: map[string]leased{token: kept}}
	gc := newGateControl(&Deps{}, host)
	cfg := testConfig().Projects[0]
	cfg.Gate.ReviewParallel = true
	if err := gc.endReviews(t.Context(), cfg, "a1", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := host.inflight[token]; !ok || len(gc.reviewDrain) != 0 {
		t.Errorf("leases = %v, drain = %v, want the other task's lease untouched", host.inflight, gc.reviewDrain)
	}
}
