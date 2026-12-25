package sched

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

var (
	worked  = []string{owner.StuckResume, owner.StuckMarkDone, owner.StuckCancel}
	retried = []string{owner.StuckRetryGate, owner.StuckResume, owner.StuckMarkDone, owner.StuckCancel}
)

// noSilentOwner fails when a needs_owner task has no open question (OA-16).
func (h *harness) noSilentOwner() {
	h.t.Helper()
	tasks, err := h.st.OpenTasks(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, task := range tasks {
		if task.State == model.TaskNeedsOwner && h.questionsOf(task.ID) == 0 {
			h.t.Errorf("task %s is %s without an open question", task.ID, model.TaskNeedsOwner)
		}
	}
}

// notesOf counts the notes pushed for task id.
func (h *harness) notesOf(id model.TaskID) int {
	return len(slices.DeleteFunc(h.nt.sent(), func(n notify.Note) bool { return n.TaskID != id }))
}

// silentStop has the worker stop twice without a status, which sends a1 to needs_owner (AW-11).
func (h *harness) silentStop(run model.Run) {
	h.t.Helper()
	h.send(run.Worker.Agent, idle())
	h.nudged(run.Worker.Agent, 1)
	h.send(run.Worker.Agent, idle())
	h.until(h.taskIn(run.TaskID, model.TaskNeedsOwner))
}

// answer answers the open question of task id with raw.
func answer(t *testing.T, svc *owner.Service, id model.TaskID, q model.OwnerQuestion, raw string) {
	t.Helper()
	if _, err := svc.Answer(t.Context(), id, raw, owner.Ref{QuestionID: q.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestNeedsOwnerAsks(t *testing.T) {
	parallel(t)
	cases := []struct {
		name string
		run  func(r *mergeRig) model.Run
		want []string
		text string
	}{
		{name: "OA-16_a_silent_stop_asks_the_owner",
			run: func(r *mergeRig) model.Run {
				run := r.startOwner("a1")
				r.silentStop(run)
				return run
			},
			want: worked, text: "a1 is needs_owner: blocked a1-1: no status; unpushed: none"},
		{name: "OA-16_a_stall_after_max_runs_asks_the_owner",
			run: func(r *mergeRig) model.Run {
				run := r.startOwner("a1")
				r.send(run.Worker.Agent, quietStall(""))
				r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
				r.send(run.Worker.Agent, quietStall(""))
				return run
			},
			want: worked, text: "a1 is needs_owner: blocked a1-1: no progress for"},
		{name: "OA-16_a_blocked_analysis_asks_the_owner",
			run: func(r *mergeRig) model.Run {
				run := r.startAnalysis("a1")
				r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "no access to the repo"})
				return run
			},
			want: worked, text: "a1 is needs_owner: blocked a1-1: no access to the repo"},
		{name: "OA-16_FP-6_a_gate_error_offers_retry_gate",
			run: func(r *mergeRig) model.Run {
				r.f.prs, r.f.errs = nil, []error{forge.ErrAuth}
				run := r.startPR("a1", "")
				r.report(run, donePR)
				return run
			},
			want: retried, text: "a1 is needs_owner: " + GateErrorDetail + "#42: "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := mergeConfig()
			cfg.Projects[0].Budgets.MaxRunsPerTask = 1
			r := prRig(t, cfg)
			r.withOwner()
			r.start()
			tc.run(r)
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			q := r.stuckQuestion("a1")
			r.checkStuck(q, tc.want, tc.text)
			r.quiet()
			if n := r.questionsOf("a1"); n != 1 {
				t.Errorf("open questions = %d, want one", n)
			}
			if n := r.notesOf("a1"); n != 1 {
				t.Errorf("notes = %d, want the question's only", n)
			}
			r.noSilentOwner()
		})
	}

	t.Run("OA-16_on_start_a_needs_owner_task_without_a_question_is_asked", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.addTask(model.Task{ID: "a1", Title: "old"})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "spawn"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "blocked a1-1: no status")
		})
		h.start()
		h.checkStuck(h.stuckQuestion("a1"), worked, "a1 is needs_owner: blocked a1-1: no status")
		h.noSilentOwner()
	})
}

func TestNeedsOwnerAnswers(t *testing.T) {
	parallel(t)
	t.Run("OA-17_retry_gate_gates_the_PR_again_and_merges", func(t *testing.T) {
		r := prRig(t, mergeConfig(), forge.PR{}, greenPR())
		r.f.errs = []error{forge.ErrAuth}
		svc := r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		answer(t, svc, "a1", r.stuckQuestion("a1"), "1")
		r.until(r.taskIn("a1", model.TaskDone))
		if v := r.events("a1", model.EventGateVerdict); len(v) != 1 {
			t.Errorf("verdicts = %q, want one", v)
		}
		if got := r.log.all(); !slices.Contains(got, merged42) {
			t.Errorf("merges = %v, want #42 merged", got)
		}
	})

	t.Run("OA-17_mark_done_closes_the_pane_and_starts_the_dependents", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		next := ownerTask("a2")
		next.After = []model.TaskID{"a1"}
		h.addTask(next)
		h.silentStop(run)
		answer(t, svc, "a1", h.stuckQuestion("a1"), "2")
		h.until(h.taskIn("a1", model.TaskDone))
		h.until(h.stopped(run.Worker.Agent))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if got := h.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("run = %s, want %s", got, model.RunCanceled)
		}
	})

	t.Run("OA-17_resume_queues_a_needs_owner_task_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.silentStop(run)
		answer(t, svc, "a1", h.stuckQuestion("a1"), "1")
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.until(h.stopped(run.Worker.Agent))
	})

	t.Run("OA-17_cancel_ends_a_needs_owner_task", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.silentStop(run)
		answer(t, svc, "a1", h.stuckQuestion("a1"), "3")
		h.until(h.taskIn("a1", model.TaskCanceled))
		h.until(h.stopped(run.Worker.Agent))
	})
}

func TestNeedsOwnerStale(t *testing.T) {
	parallel(t)
	t.Run("OA-18_a_task_that_ended_done_closes_its_question_with_an_event", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		h.silentStop(h.startOwner("a1"))
		q := h.stuckQuestion("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskDone, "merged by hand")
		})
		h.until(func() bool { return h.questionsOf("a1") == 0 })
		got, err := h.st.Question(t.Context(), q.ID)
		if want := owner.StaleAnswer + "a1 is done"; err != nil || got.Answer != want {
			t.Errorf("question = %+v, %v; want it closed with %q", got, err, want)
		}
		evs := h.events("a1", model.EventQuestionAnswered)
		if len(evs) == 0 || !strings.HasSuffix(evs[len(evs)-1], owner.StaleAnswer+"a1 is done") {
			t.Errorf("question_answered = %q, want the stale close", evs)
		}
		h.noSilentOwner()
	})
}

func TestNeedsOwnerFaults(t *testing.T) {
	parallel(t)
	t.Run("OA-16_an_unwritable_question_leaves_the_task_running_and_is_retried", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		run := h.startAnalysis("a1")
		h.fault("owner_questions", "INSERT")
		h.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "no access to the repo"})
		h.until(h.logged(stepFailed))
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task after the fault = %s, want it left %s", got, model.TaskRunning)
		}
		h.noSilentOwner()
		h.clearFault("owner_questions", "INSERT")
		h.advance(RetryAfter)
		h.until(h.taskIn("a1", model.TaskNeedsOwner))
		h.checkStuck(h.stuckQuestion("a1"), worked, "no access to the repo")
		h.noSilentOwner()
	})

	t.Run("GH-16_an_unwritable_nudge_back_leaves_the_run_reported_and_is_retried", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.fault("timers", "INSERT")
		r.report(run, model.Result{Kind: model.ResultPushed, Branch: headBranch})
		r.until(r.logged(stepFailed))
		if got := r.run(run.ID).State; got != model.RunReported {
			t.Errorf("run after the fault = %s, want it left %s", got, model.RunReported)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want none before the nudge is written", got)
		}
		r.clearFault("timers", "INSERT")
		r.advance(RetryAfter)
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
	})
}
