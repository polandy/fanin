package sched

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// onLoop runs fn on the loop goroutine and waits until the loop's next wait, so that step's progress check is done.
func (h *harness) onLoop(fn func(context.Context)) {
	h.t.Helper()
	ran := make(chan int64, 1)
	h.postOff(h.t.Context(), func(ctx context.Context) {
		fn(ctx)
		ran <- h.waits.Load()
	})
	after := int64(-1)
	h.until(func() bool {
		if after < 0 {
			select {
			case after = <-ran:
			default:
				return false
			}
		}
		return h.waits.Load() > after
	})
}

// disarmTimers disarms the armed timers of task id whose kind keep accepts, with the progress check off: the
// write wakes the loop, and whether its step checks before the pass that repairs the gap is up to the scheduler.
func (h *harness) disarmTimers(id model.TaskID, keep func(kind string) bool) {
	h.t.Helper()
	if !h.unchecked.Load() { // else a test may hold the loop inside a check, where uncheck would deadlock
		h.uncheck()
	}
	all, err := h.st.ArmedTimers(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, tm := range all {
			if tm.TaskID == id && keep(tm.Kind) {
				if err := tx.DisarmTimer(ctx, tm.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// uncheck turns the progress check off before it waits out the steps in flight, so no check reads the store after
// and no gate read in flight arms a timer again.
func (h *harness) uncheck() {
	h.t.Helper()
	h.unchecked.Store(true)
	h.quiet()
	h.noBackground()
	h.quiet()
}

// reconciled waits until task id has a reconciled event with reason.
func (h *harness) reconciled(id model.TaskID, reason string) {
	h.t.Helper()
	h.until(func() bool { return slices.Contains(h.events(id, model.EventReconciled), reason) })
}

func TestReconcile(t *testing.T) {
	parallel(t)
	t.Run("WD-8_a_timer_the_test_removes_behind_the_loop_is_no_violation", func(t *testing.T) {
		r := strandedGate(t)
		var found []string
		r.onViolation = func(v string) { found = append(found, v) }
		r.disarmTimers("a1", gateTimer)
		r.onLoop(func(context.Context) {}) // a whole step, its check included, after the disarm
		if len(found) != 0 {
			t.Errorf("violations = %q, want none for a gap the test made itself", found)
		}
	})

	t.Run("WD-8_a_live_run_nobody_observes_is_observed_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.start()
		run := h.startOwner("a1")
		h.onLoop(func(context.Context) { h.s.unwatch(run.ID) })
		before := len(h.rt.observes())
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileUnwatched)
		h.until(func() bool { return len(h.rt.observes()) > before })
		if got := h.rt.observes()[before].Agent; got != run.Worker.Agent {
			t.Errorf("observed %q again, want %q", got, run.Worker.Agent)
		}
	})

	t.Run("WD-8_a_working_run_without_its_timers_gets_them_armed_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		h.disarmTimers("a1", func(string) bool { return true })
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileNoTimers)
		got := h.timers("a1")
		now := h.clk.Now()
		if got[TimerStall] != now.Add(stallAfter) || got[TimerTimeout] != now.Add(workerTimeout) {
			t.Errorf("timers = %v, want stall at %v and worker_timeout at %v", got, now.Add(stallAfter),
				now.Add(workerTimeout))
		}
	})

	t.Run("WD-8_a_gating_task_without_a_gate_read_reads_the_gate_again", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.disarmTimers("a1", gateTimer)
		reads := r.f.prReads()
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcileNoGate)
		r.until(func() bool { return r.f.prReads() > reads })
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want it left %s", got, model.TaskGating)
		}
	})

	t.Run("WD-8_a_gating_task_whose_latest_run_has_no_result_still_gets_one_gate_read", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2,
				Branch: run.Branch, Token: "t2", State: model.RunReported})
		})
		r.disarmTimers("a1", gateTimer)
		reads := r.f.prReads()
		r.advance(ReconcileEvery)
		r.reconciled("a1", ReconcileNoGate)
		r.until(func() bool { return r.f.prReads() > reads })
		if got := r.f.prReads(); got != reads+1 {
			t.Errorf("PR reads = %d, want exactly one more than %d", got, reads)
		}
	})

	t.Run("WD-8_a_gating_task_that_waits_for_the_go_is_left_alone", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.ready("a1", prNumber)
		reads := r.f.prReads()
		r.advance(2 * ReconcileEvery)
		if got := r.events("a1", model.EventReconciled); len(got) != 0 {
			t.Errorf("reconciled = %q, want none: the ready verdict waits for the go", got)
		}
		if got := r.f.prReads(); got != reads {
			t.Errorf("PR reads = %d, want %d", got, reads)
		}
	})

	t.Run("WD-8_a_stopped_task_without_a_question_asks_the_owner", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		h.addTask(model.Task{ID: "a1", Title: whyStuck})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "spawn"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskFailed, "spawn failed a-1: gone")
		})
		h.quiet() // the loop asks once per state event; answering before it is done gets a re-ask, not a reconcile
		q := h.stuckQuestion("a1")
		h.unchecked.Store(true)
		h.fault("owner_questions", "INSERT") // the re-ask on the answer fails (OA-51), so the pass asks
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.AnswerQuestion(ctx, q.ID, q.Options[0].Label, model.AnsweredByOwner)
		})
		h.quiet()
		h.clearFault("owner_questions", "INSERT")
		h.unchecked.Store(false)
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileNoQuestion)
		if got := h.stuckQuestion("a1"); got.ID == q.ID {
			t.Errorf("open question = %s, want a new one", got.ID)
		}
	})

	t.Run("WD-8_a_timer_its_task_no_longer_needs_is_disarmed", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "a1", Kind: gate.TimerWait,
				DueAt: h.clk.Now().Add(24 * time.Hour)})
			return err
		})
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileStaleTimer+gate.TimerWait)
		if _, ok := h.timers("a1")[gate.TimerWait]; ok {
			t.Errorf("timers = %v, want no %s on a running task", h.timers("a1"), gate.TimerWait)
		}
	})

	t.Run("WD-8_a_question_its_task_no_longer_needs_is_closed_once_the_store_takes_it", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		h.startOwner("a1")
		h.fault("owner_questions", "UPDATE")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", Kind: model.QuestionStuck,
				Question: "a1 is failed: what now?", Options: []model.Option{{Label: "resume"}, {Label: "cancel"}}})
			return err
		})
		h.advance(ReconcileEvery)
		h.until(h.logged(reconcileCloseFailed))
		if n := h.questionsOf("a1"); n != 1 {
			t.Errorf("open questions of a1 = %d, want 1 while the store refuses the close", n)
		}
		h.clearFault("owner_questions", "UPDATE")
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileStaleQuestion)
		if n := h.questionsOf("a1"); n != 0 {
			t.Errorf("open questions of a1 = %d, want 0", n)
		}
	})

	t.Run("WD-8_two_stale_questions_of_one_task_are_closed_in_one_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		h.startOwner("a1")
		h.fault("owner_questions", "UPDATE")
		for _, q := range []string{"a1 is failed: what now?", "a1 is failed: still stuck?"} {
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", Kind: model.QuestionStuck,
					Question: q, Options: []model.Option{{Label: "resume"}, {Label: "cancel"}}})
				return err
			})
		}
		if n := h.questionsOf("a1"); n != 2 {
			t.Fatalf("open questions of a1 = %d, want 2 before the pass", n)
		}
		h.advance(ReconcileEvery)
		h.until(h.logged(reconcileCloseFailed))
		if n := h.questionsOf("a1"); n != 2 {
			t.Errorf("open questions of a1 = %d, want 2 while the store refuses the close", n)
		}
		h.clearFault("owner_questions", "UPDATE")
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileStaleQuestion)
		if n := h.questionsOf("a1"); n != 0 {
			t.Errorf("open questions of a1 = %d, want 0", n)
		}
		n := 0
		for _, e := range h.events("a1", model.EventReconciled) {
			if strings.Contains(e, ReconcileStaleQuestion) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("stale-question events = %d, want 1 for the task", n)
		}
	})

	t.Run("WD-8_an_unreadable_store_fails_the_step_and_repairs_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.start()
		h.startOwner("a1")
		h.disarmTimers("a1", func(string) bool { return true })
		h.fault("timers", "INSERT")
		h.clk.Advance(ReconcileEvery)
		h.until(h.logged(stepFailed))
		if got := h.events("a1", model.EventReconciled); len(got) != 0 {
			t.Errorf("reconciled = %q, want none while the store refuses the write", got)
		}
		h.clearFault("timers", "INSERT")
		h.advance(RetryAfter)
		h.reconciled("a1", ReconcileNoTimers)
	})

	t.Run("WD-8_a_timer_of_an_ended_task_is_disarmed", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: "done by hand"})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskDone} {
				if err := tx.SetTaskState(ctx, "a1", st, "by hand"); err != nil {
					return err
				}
			}
			return nil
		})
		h.quiet()
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "a1", Kind: TimerStall,
				DueAt: h.clk.Now().Add(24 * time.Hour)})
			return err
		})
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileStaleTimer+TimerStall)
		if got := h.timers("a1"); len(got) != 0 {
			t.Errorf("timers = %v, want none on a done task", got)
		}
	})

	t.Run("WD-8_a_failed_owner_ask_is_logged_and_asked_again_by_the_next_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.withOwner()
		h.start()
		h.addTask(model.Task{ID: "a1", Title: whyStuck})
		h.fault("owner_questions", "INSERT")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "spawn"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskFailed, "spawn failed a-1: gone")
		})
		h.advance(ReconcileEvery)
		h.until(h.logged(reconcileAskFailed))
		if n := h.questionsOf("a1"); n != 0 {
			t.Errorf("open questions of a1 = %d, want none while the store refuses the ask", n)
		}
		h.clearFault("owner_questions", "INSERT")
		h.advance(ReconcileEvery)
		h.reconciled("a1", ReconcileNoQuestion)
		h.stuckQuestion("a1")
	})

	t.Run("WD-8_unreadable_questions_fail_the_step", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.withOwner()
		h.start()
		h.startOwner("a1")
		h.disarmTimers("a1", func(string) bool { return true })
		h.sql(`DROP TABLE owner_questions`)
		h.clk.Advance(ReconcileEvery)
		h.until(h.logged(stepFailed))
		if got := h.events("a1", model.EventReconciled); len(got) != 0 {
			t.Errorf("reconciled = %q, want none on an unreadable store", got)
		}
		if got := h.timers("a1"); len(got) != 0 {
			t.Errorf("timers = %v, want none armed on an unreadable store", got)
		}
	})
}

func TestHeadRetryTimerSurvivesReconcile(t *testing.T) {
	s := wired(&Scheduler{})
	task := model.Task{ID: "a1", State: model.TaskRunning}
	reported := []model.Run{{ID: "a1-reported", State: model.RunReported}}
	for _, tc := range []struct {
		name      string
		runs      []model.Run
		kind      string
		wantStale bool
	}{
		{"GH-28_the_head_retry_of_a_reported_run_is_kept", reported, TimerHeadRetry, false},
		{"WD-8_a_stall_timer_of_a_reported_run_is_stale", reported, TimerStall, true},
		{"GH-28_the_head_retry_of_a_task_without_a_live_run_is_stale", nil, TimerHeadRetry, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := s.gapsOf(task, tc.runs, []store.Timer{{ID: "t1", TaskID: "a1", Kind: tc.kind}}, false, false)
			if got := len(g.stale) == 1; got != tc.wantStale {
				t.Errorf("stale = %v, want %v for %s", g.stale, tc.wantStale, tc.kind)
			}
		})
	}
}
