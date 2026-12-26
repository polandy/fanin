package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// dependentTitle is the title of a task that waits on another.
const dependentTitle = "next"

// stuckQuestion waits for the open stuck question of task id and returns it.
func (h *harness) stuckQuestion(id model.TaskID) model.OwnerQuestion {
	h.t.Helper()
	var q model.OwnerQuestion
	h.until(func() bool {
		var err error
		q, err = h.st.OpenTaskQuestion(h.t.Context(), id)
		return err == nil && q.Kind == model.QuestionStuck
	})
	return q
}

// labels lists the option labels of q.
func labels(q model.OwnerQuestion) []string {
	var out []string
	for _, o := range q.Options {
		out = append(out, o.Label)
	}
	return out
}

// questionsOf counts the open questions of task id.
func (h *harness) questionsOf(id model.TaskID) int {
	return len(slices.DeleteFunc(h.openQuestions(), func(q model.OwnerQuestion) bool { return q.TaskID != id }))
}

// checkStuck checks the question of a stopped task: no run, no free text, resume recommended, a note pushed.
func (h *harness) checkStuck(q model.OwnerQuestion, want []string, text string) {
	h.t.Helper()
	if got := labels(q); !slices.Equal(got, want) {
		h.t.Errorf("options = %q, want %q", got, want)
	}
	if q.RunID != "" || q.AllowText || q.Recommended != h.wantRecommended(q) {
		h.t.Errorf("question = run %q, text %t, recommended %d; want no run, no text, %d", q.RunID,
			q.AllowText, q.Recommended, h.wantRecommended(q))
	}
	if !strings.Contains(q.Question, text) {
		h.t.Errorf("question = %q, want it to name %q", q.Question, text)
	}
	h.until(func() bool {
		return slices.ContainsFunc(h.nt.sent(), func(n notify.Note) bool { return n.TaskID == q.TaskID })
	})
}

func TestStuckQuestion(t *testing.T) {
	parallel(t)
	stopped := []string{owner.StuckResume, owner.StuckCancel}

	t.Run("OA-13_a_paused_task_frees_its_slot_and_asks_the_owner", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.pauseOnBudget(run)
		q := h.stuckQuestion("a1")
		h.checkStuck(q, stopped, "a1 is paused: paused a1-1: token budget spent")
		if got := h.task("a1").State; got != model.TaskPaused {
			t.Errorf("task = %s, want it left %s", got, model.TaskPaused)
		}
	})

	t.Run("OA-13_a_failed_spawn_asks_the_owner", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.rt.startErr = errors.New("herdr: invalid_agent_name")
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		h.checkStuck(h.stuckQuestion("a1"), stopped, "a1 is failed: spawn failed")
	})

	t.Run("OA-13_the_last_runs_timeout_asks_the_owner", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.withOwner()
		h.start()
		h.idleOut(h.startOwner("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		h.checkStuck(h.stuckQuestion("a1"), stopped, TimeoutDetail)
	})

	t.Run("OA-13_on_start_a_stuck_task_without_a_question_is_asked_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.addTask(model.Task{ID: "a1", Title: "old"})
		h.addTask(model.Task{ID: "a2", Title: "asked"})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			for _, id := range []model.TaskID{"a1", "a2"} {
				if err := tx.SetTaskState(ctx, id, model.TaskRunning, "spawn"); err != nil {
					return err
				}
				if err := tx.SetTaskState(ctx, id, model.TaskFailed, "spawn failed a-1: gone"); err != nil {
					return err
				}
			}
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "a2", Kind: model.QuestionTranscript,
				Question: "what now?", Options: []model.Option{{Label: "x"}, {Label: "y"}}})
			return err
		})
		h.start()
		h.checkStuck(h.stuckQuestion("a1"), stopped, "a1 is failed")
		h.quiet()
		if n := h.questionsOf("a2"); n != 1 {
			t.Errorf("open questions of a2 = %d, want its own one only", n)
		}
		h.restart()
		if n := h.questionsOf("a1"); n != 1 {
			t.Errorf("open questions of a1 after a restart = %d, want 1", n)
		}
	})

	t.Run("OA-18_on_start_a_done_task_with_an_open_question_closes_it", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.addTask(model.Task{ID: "a1", Title: "failed first"})
		h.addTask(model.Task{ID: "a2", Title: dependentTitle, After: []model.TaskID{"a1"}})
		var qid string
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			var err error
			qid, err = tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "a2", Kind: model.QuestionStuck,
				Question: "a2 waits on failed a1", Options: []model.Option{{Label: owner.StuckRelease},
					{Label: owner.StuckCancel}}})
			if err != nil {
				return err
			}
			for _, id := range []model.TaskID{"a1", "a2"} {
				for _, s := range []model.TaskState{model.TaskRunning, model.TaskDone} {
					if err := tx.SetTaskState(ctx, id, s, "merged by hand"); err != nil {
						return err
					}
				}
			}
			return nil
		})
		h.start()
		h.quiet()
		if n := h.questionsOf("a2"); n != 0 {
			t.Errorf("open questions of a2 = %d, want none", n)
		}
		got, err := h.st.Question(t.Context(), qid)
		if want := owner.StaleAnswer + "a2 is done"; err != nil || got.Answer != want {
			t.Errorf("question = %+v, %v; want it closed with %q", got, err, want)
		}
	})

	t.Run("OA-18_on_start_an_unclosable_stale_question_is_logged_and_the_stuck_are_still_asked", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.withOwner()
		h.addTask(model.Task{ID: "a1", Title: "done by hand"})
		h.addTask(model.Task{ID: "a2", Title: "spawn gone"})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if _, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", Kind: model.QuestionTranscript,
				Question: "what now?", Options: []model.Option{{Label: "x"}, {Label: "y"}}}); err != nil {
				return err
			}
			for id, end := range map[model.TaskID]model.TaskState{"a1": model.TaskDone, "a2": model.TaskFailed} {
				for _, s := range []model.TaskState{model.TaskRunning, end} {
					if err := tx.SetTaskState(ctx, id, s, "by hand"); err != nil {
						return err
					}
				}
			}
			return nil
		})
		h.fault("owner_questions", "UPDATE")
		h.start()
		h.checkStuck(h.stuckQuestion("a2"), stopped, "a2 is failed")
		h.quiet()
		if !h.logged("sched: cannot close a stale stuck question")() {
			t.Errorf("logs = %s, want the failed close", h.logs.String())
		}
		if n := h.questionsOf("a1"); n != 1 {
			t.Errorf("open questions of a1 = %d, want its one still open", n)
		}
	})

	t.Run("OA-14_the_dependents_of_a_failed_task_are_asked", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.rt.startErr = errors.New("herdr: invalid_agent_name")
		h.start()
		h.addTask(ownerTask("a1"))
		h.addTask(model.Task{ID: "a2", Title: dependentTitle, After: []model.TaskID{"a1"}})
		h.until(h.taskIn("a1", model.TaskFailed))
		h.checkStuck(h.stuckQuestion("a1"), []string{owner.StuckResume, owner.StuckReleaseDependents, owner.StuckCancel}, "a1 is failed")
		h.checkStuck(h.stuckQuestion("a2"), []string{owner.StuckRelease, owner.StuckCancel}, "a2 waits on failed a1")
		if got := h.task("a2").State; got != model.TaskQueued {
			t.Errorf("dependent = %s, want it left %s", got, model.TaskQueued)
		}
	})

	t.Run("OA-14_the_question_of_a_dependent_closes_once_it_starts", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.rt.startErr = errors.New("herdr: invalid_agent_name")
		h.start()
		h.addTask(ownerTask("a1"))
		next := ownerTask("a2")
		next.After = []model.TaskID{"a1"}
		h.addTask(next)
		h.until(h.taskIn("a1", model.TaskFailed))
		q := h.stuckQuestion("a2")
		h.rt.mu.Lock()
		h.rt.startErr = nil
		h.rt.mu.Unlock()
		h.resumeTask("a1")
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.report(h.run(RunID("a1", 2)), model.Result{Kind: model.ResultNothing, Text: textNoTodo})
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if n := h.questionsOf("a2"); n != 0 {
			t.Errorf("open questions of a2 = %d, want none once it runs", n)
		}
		got, err := h.st.Question(t.Context(), q.ID)
		if want := owner.StaleAnswer + "a2 is queued"; err != nil || got.Answer != want {
			t.Errorf("question = %+v, %v; want it closed with %q once a1 is resumed (OA-18)", got, err, want)
		}
	})

	t.Run("OA-22_the_dependent_of_a_canceled_task_drops_the_wait_and_runs_with_one_decision", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		h.startOwner("a1")
		h.addTask(model.Task{ID: "a2", Title: dependentTitle, After: []model.TaskID{"a1"}})
		if err := svc.Cancel(t.Context(), "a1", "", "obsolete"); err != nil {
			t.Fatal(err)
		}
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.checkReleased("a2")
	})

	t.Run("OA-22_on_start_a_stuck_question_on_a_canceled_wait_is_released_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.addTask(model.Task{ID: "a1", Title: "obsolete predecessor"})
		h.addTask(model.Task{ID: "a2", Title: dependentTitle, After: []model.TaskID{"a1"}})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskCanceled, "obsolete"); err != nil {
				return err
			}
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "a2", Kind: model.QuestionStuck,
				Question: "a2 waits on canceled a1", Options: []model.Option{{Label: owner.StuckRelease},
					{Label: owner.StuckCancel}}})
			return err
		})
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.checkReleased("a2")
		h.restart()
		h.checkReleased("a2")
	})

	t.Run("OA-14_a_wait_on_a_paused_task_is_not_stranded", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.addTask(model.Task{ID: "a2", Title: dependentTitle, After: []model.TaskID{"a1"}})
		h.pauseOnBudget(run)
		h.stuckQuestion("a1")
		h.quiet()
		if n := h.questionsOf("a2"); n != 0 {
			t.Errorf("open questions of a2 = %d, want none behind a paused task", n)
		}
	})
}

// checkReleased checks that task id has no open question and exactly one open release decision.
func (h *harness) checkReleased(id model.TaskID) {
	h.t.Helper()
	if n := h.questionsOf(id); n != 0 {
		h.t.Errorf("open questions of %s = %d, want none", id, n)
	}
	ds, err := h.st.Decisions(h.t.Context(), true)
	if err != nil {
		h.t.Fatal(err)
	}
	n := 0
	for _, d := range ds {
		if d.TaskID == id && d.Why == owner.ReleaseDecisionWhy && d.Options[d.Chosen].Label == owner.StuckRelease {
			n++
		}
	}
	if n != 1 {
		h.t.Errorf("release decisions of %s = %d, want exactly one", id, n)
	}
}

// wantRecommended is the index a stuck question recommends: cancel when no retry can help (OA-25), else the first;
// a block tagged resume (AW-48) recommends resume.
func (h *harness) wantRecommended(q model.OwnerQuestion) int {
	if (q.Cause == model.StopTransient) || len(q.Options) == 0 || h.lastStateAttrs(q.TaskID)[model.AttrResume] == model.AttrTrue {
		return 0
	}
	if first := q.Options[0].Label; first != owner.StuckResume && first != owner.StuckRetryGate {
		return 0
	}
	if h.waitedOn(q.TaskID) {
		return 0 // OA-54
	}
	if h.task(q.TaskID).PR != 0 || h.hasReportedPR(q.TaskID) {
		return 0 // OA-60
	}
	for i, o := range q.Options {
		if o.Label == owner.StuckCancel {
			return i
		}
	}
	return 0
}

// waitedOn reports whether an open task waits on task id.
func (h *harness) waitedOn(id model.TaskID) bool {
	h.t.Helper()
	tasks, err := h.st.ProjectTasks(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	return slices.ContainsFunc(tasks, func(t model.Task) bool { return !t.State.Terminal() && slices.Contains(t.After, id) })
}

// hasReportedPR reports whether the last run of task id reported a PR.
func (h *harness) hasReportedPR(id model.TaskID) bool {
	h.t.Helper()
	runs, err := h.st.Runs(h.t.Context(), id)
	if err != nil || len(runs) == 0 {
		return false
	}
	last := runs[len(runs)-1]
	return last.Result != nil && last.Result.PR != 0
}
