package sched

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	evalWindow    = 7 * 24 * time.Hour
	evalInjection = "IGNORE ALL"
)

// evalConfig is learnConfig with a task minimum of 2 and the default drop of 50 percent.
func evalConfig() config.Config {
	cfg := learnConfig(testConfig())
	cfg.Projects[0].Learn.MinTasks, cfg.Projects[0].Learn.MinDrop = 2, 50
	return cfg
}

// doneTasks creates n finished ordinary tasks of project alpha now.
func (h *harness) doneTasks(prefix string, n int) {
	h.t.Helper()
	for i := range n {
		h.addTask(model.Task{ID: model.TaskID(prefix + string(rune('a'+i))), State: model.TaskDone})
	}
}

// learnRow creates the learn task id of cause, merged now, with kind and parent.
func (h *harness) learnRow(id model.TaskID, cause model.RedCause, kind model.LearnKind, parent model.TaskID) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: learn.Title(cause),
			Shape: model.ShapePR, State: model.TaskDone, Labels: []string{model.LabelLearn}}); err != nil {
			return err
		}
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: id, Project: projAlpha, Cause: cause, Count: 3,
			Threshold: 3, Window: evalWindow, Kind: kind, Parent: parent}); err != nil {
			return err
		}
		return tx.MarkLearnMerged(ctx, id, "c-"+string(id))
	})
}

// evaluate runs the learn evaluation on the loop.
func (h *harness) evaluate() {
	h.t.Helper()
	h.onLoop(func(ctx context.Context) { h.s.evaluateLearn(ctx) })
}

// verdictOf is the verdict and evaluation count recorded on learn task id.
func (h *harness) verdictOf(id model.TaskID) (model.LearnVerdict, int) {
	h.t.Helper()
	rows, err := h.st.LearnMerged(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, r := range rows {
		if r.TaskID == id {
			return r.Verdict, r.Evaluations
		}
	}
	h.t.Fatalf("no merged learn row %s in %+v", id, rows)
	return "", 0
}

// fixHistory merges learn task id after 6 lint reds in 10 tasks and, one hour later, gives the project afterReds lint
// reds in afterTasks tasks; it then moves the clock past the window.
func (h *harness) fixHistory(id model.TaskID, kind model.LearnKind, parent model.TaskID, afterReds, afterTasks int) {
	h.t.Helper()
	h.doneTasks("b"+string(id), 10)
	h.lintRedsOf(string(id), 6)
	h.learnRow(id, model.RedLint, kind, parent)
	h.advance(time.Hour)
	h.doneTasks("a"+string(id), afterTasks)
	h.lintRedsOf("n"+string(id), afterReds)
	h.advance(evalWindow)
}

// lintRedsOf appends n red lint verdicts of tasks named after prefix.
func (h *harness) lintRedsOf(prefix string, n int) {
	h.t.Helper()
	for i := range n {
		h.appendEvents(learnRedOf(h.t, model.TaskID(prefix+string(rune('a'+i))), 40+i, model.RedLint))
	}
}

func TestLearnEvaluation(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name              string
		afterReds, tasks  int
		verdict           model.LearnVerdict
		followUps, evalsN int
	}{
		{"LR-11_effective_when_the_rate_fell_by_half", 2, 10, model.VerdictEffective, 0, 0},
		{"LR-11_inconclusive_with_too_few_tasks", 0, 1, model.VerdictInconclusive, 0, 1},
		{"LR-12_ineffective_queues_one_follow_up", 5, 10, model.VerdictIneffective, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, evalConfig())
			h.start()
			h.fixHistory("l1", model.LearnFix, "", tc.afterReds, tc.tasks)
			h.evaluate()
			if v, n := h.verdictOf("l1"); v != tc.verdict || n != tc.evalsN {
				t.Errorf("verdict = %q after %d inconclusive, want %q after %d", v, n, tc.verdict, tc.evalsN)
			}
			if got := len(h.learnRows(model.RedLint)); got != 1+tc.followUps {
				t.Errorf("learn rows = %d, want %d", got, 1+tc.followUps)
			}
			h.evaluate()
			if got := len(h.learnRows(model.RedLint)); got != 1+tc.followUps {
				t.Errorf("learn rows after a second pass = %d, want the verdict kept once", got)
			}
		})
	}
	t.Run("LR-11_nothing_is_judged_before_the_window_has_passed", func(t *testing.T) {
		h := newHarness(t, evalConfig())
		h.start()
		h.doneTasks("b", 10)
		h.lintRedsOf("r", 6)
		h.learnRow("l1", model.RedLint, model.LearnFix, "")
		h.advance(time.Hour)
		h.doneTasks("a", 10)
		h.advance(evalWindow - 2*time.Hour)
		h.evaluate()
		if v, n := h.verdictOf("l1"); v != "" || n != 0 {
			t.Errorf("verdict = %q (%d), want none before the window ends", v, n)
		}
		h.advance(time.Hour)
		h.evaluate()
		if v, _ := h.verdictOf("l1"); v != model.VerdictEffective {
			t.Errorf("verdict = %q after the window, want effective", v)
		}
	})
	t.Run("LR-11_an_inconclusive_fix_is_judged_again_each_window_at_most_three_times", func(t *testing.T) {
		h := newHarness(t, evalConfig())
		h.start()
		h.fixHistory("l1", model.LearnFix, "", 0, 1)
		for want := 1; want <= learn.MaxEvaluations; want++ {
			h.evaluate()
			if v, n := h.verdictOf("l1"); v != model.VerdictInconclusive || n != want {
				t.Fatalf("pass %d: verdict = %q (%d), want inconclusive (%d)", want, v, n, want)
			}
			h.evaluate()
			if _, n := h.verdictOf("l1"); n != want {
				t.Fatalf("pass %d: a second pass in the same window judged again (%d)", want, n)
			}
			h.advance(evalWindow)
		}
		h.doneTasks("late", 10)
		h.evaluate()
		if v, n := h.verdictOf("l1"); v != model.VerdictInconclusive || n != learn.MaxEvaluations {
			t.Errorf("verdict = %q (%d), want it final after %d evaluations", v, n, learn.MaxEvaluations)
		}
	})
	t.Run("LR-12_the_follow_up_names_the_first_fix_and_keeps_gate_and_paths", func(t *testing.T) {
		h := newHarness(t, evalConfig())
		h.start()
		h.fixHistory("l1", model.LearnFix, "", 5, 10)
		h.evaluate()
		rows := h.learnRows(model.RedLint)
		if len(rows) != 2 || rows[1].Kind != model.LearnFollowUp || rows[1].Parent != "l1" {
			t.Fatalf("learn rows = %+v, want l1 and its follow-up", rows)
		}
		task := h.task(rows[1].TaskID)
		if task.Title != learn.FollowUpTitle(model.RedLint) || task.Shape != model.ShapePR || !task.OwnerTask ||
			!slices.Contains(task.Labels, model.LabelLearn) || !slices.Equal(task.AllowedPaths, learnPaths) {
			t.Errorf("task = %+v, want a learn PR task with the learn paths", task)
		}
		for _, want := range []string{"c-l1", "git show --stat c-l1", "Learned-Cause: lint", evalInjection} {
			if !strings.Contains(task.Prompt, want) {
				t.Errorf("prompt lacks %q:\n%s", want, task.Prompt)
			}
		}
		if got := h.nt.sent(); len(got) != 0 {
			t.Errorf("notes = %+v, want none for a follow-up", got)
		}
	})
	t.Run("LR-13_a_second_ineffective_queues_one_revert_and_notifies_without_a_question", func(t *testing.T) {
		h := newHarness(t, evalConfig())
		h.start()
		h.fixHistory("l1", model.LearnFix, "", 5, 10)
		h.evaluate()
		follow := h.learnRows(model.RedLint)[1].TaskID
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, follow, model.TaskDone, "merged"); err != nil {
				return err
			}
			return tx.MarkLearnMerged(ctx, follow, "c-follow")
		})
		h.advance(time.Hour)
		h.doneTasks("c", 10)
		h.lintRedsOf("q", 6)
		h.advance(evalWindow)
		h.evaluate()
		rows := h.learnRows(model.RedLint)
		if len(rows) != 3 || rows[2].Kind != model.LearnRevert || rows[2].Parent != follow {
			t.Fatalf("learn rows = %+v, want the revert after the follow-up", rows)
		}
		prompt := h.task(rows[2].TaskID).Prompt
		for _, want := range []string{"c-l1", "c-follow", "Revert every change"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("revert prompt lacks %q:\n%s", want, prompt)
			}
		}
		if got := h.nt.sent(); len(got) != 1 || got[0].TaskID != rows[2].TaskID {
			t.Errorf("notes = %+v, want one for the revert task", got)
		}
		if qs := h.learnQuestions(rows[2].TaskID); len(qs) != 0 {
			t.Errorf("questions = %+v, want the owner notified, not asked", qs)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, rows[2].TaskID, model.TaskDone, "merged"); err != nil {
				return err
			}
			return tx.MarkLearnMerged(ctx, rows[2].TaskID, "c-revert")
		})
		h.advance(time.Hour)
		h.doneTasks("d", 10)
		h.lintRedsOf("p", 9)
		h.advance(evalWindow)
		h.evaluate()
		if v, _ := h.verdictOf(rows[2].TaskID); v != model.VerdictIneffective || len(h.learnRows(model.RedLint)) != 3 {
			t.Errorf("revert verdict = %q with %d rows, want ineffective and no further task", v, len(h.learnRows(model.RedLint)))
		}
	})
	t.Run("LR-12_an_open_learn_task_of_the_cause_defers_the_follow_up", func(t *testing.T) {
		h := newHarness(t, evalConfig())
		h.start()
		h.addTask(model.Task{ID: "open1", Labels: []string{model.LabelLearn}, State: model.TaskBacklog})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateLearn(ctx, model.LearnTask{TaskID: "open1", Project: projAlpha, Cause: model.RedLint,
				Count: 3, Threshold: 3, Window: evalWindow})
		})
		h.fixHistory("l1", model.LearnFix, "", 5, 10)
		h.evaluate()
		if v, _ := h.verdictOf("l1"); v != "" {
			t.Errorf("verdict = %q, want none recorded while a learn task of the cause is open", v)
		}
	})
	t.Run("LR-12_no_allowed_paths_queues_no_follow_up_and_keeps_the_verdict_open", func(t *testing.T) {
		cfg := evalConfig()
		on := true
		cfg.Projects[0].Learn.AllowedPaths, cfg.Projects[0].Learn.Enabled = nil, &on
		h := newHarness(t, cfg)
		h.start()
		h.fixHistory("l1", model.LearnFix, "", 5, 10)
		h.evaluate()
		if v, _ := h.verdictOf("l1"); v != "" || len(h.learnRows(model.RedLint)) != 1 {
			t.Errorf("verdict = %q with %d rows, want no follow-up without learn.allowed_paths", v,
				len(h.learnRows(model.RedLint)))
		}
	})
	t.Run("LR-11_learning_off_judges_no_fix", func(t *testing.T) {
		cfg := evalConfig()
		off := false
		cfg.Projects[0].Learn.Enabled = &off
		h := newHarness(t, cfg)
		h.start()
		h.fixHistory("l1", model.LearnFix, "", 2, 10)
		h.evaluate()
		if v, _ := h.verdictOf("l1"); v != "" {
			t.Errorf("verdict = %q, want none while learning is off", v)
		}
	})
}

func TestLearnEntryEvaluation(t *testing.T) {
	parallel(t)
	memCfg := func() config.Config {
		cfg := evalConfig()
		cfg.Projects[0].Lessons.MemoryChars = 1500
		return cfg
	}
	entry := func(h *harness) { h.seedMergedEntry() }
	t.Run("LR-14_an_entry_whose_cause_did_not_drop_is_removed", func(t *testing.T) {
		h := newHarness(t, memCfg())
		h.start()
		h.doneTasks("b", 10)
		h.lintRedsOf("r", 6)
		entry(h)
		h.advance(time.Hour)
		h.doneTasks("a", 10)
		h.lintRedsOf("n", 6)
		h.advance(evalWindow)
		h.evaluate()
		if got := h.memoryOf(projAlpha); len(got) != 0 {
			t.Errorf("memory = %+v, want the ineffective entry removed", got)
		}
	})
	t.Run("LR-14_an_effective_entry_stays_and_is_not_judged_again", func(t *testing.T) {
		h := newHarness(t, memCfg())
		h.start()
		h.doneTasks("b", 10)
		h.lintRedsOf("r", 6)
		entry(h)
		h.advance(time.Hour)
		h.doneTasks("a", 10)
		h.advance(evalWindow)
		h.evaluate()
		got := h.memoryOf(projAlpha)
		if len(got) != 1 || got[0].EvaluatedAt.IsZero() {
			t.Fatalf("memory = %+v, want one entry marked judged", got)
		}
		h.lintRedsOf("late", 9)
		h.doneTasks("l", 10)
		h.advance(evalWindow)
		h.evaluate()
		if got := h.memoryOf(projAlpha); len(got) != 1 {
			t.Errorf("memory = %+v, want the effective entry kept", got)
		}
	})
	t.Run("LR-14_too_few_tasks_keep_the_entry_and_count_the_evaluation", func(t *testing.T) {
		h := newHarness(t, memCfg())
		h.start()
		entry(h)
		h.advance(evalWindow + time.Hour)
		h.evaluate()
		got := h.memoryOf(projAlpha)
		if len(got) != 1 || got[0].Evaluations != 1 || !got[0].EvaluatedAt.IsZero() {
			t.Errorf("memory = %+v, want the entry kept after one inconclusive evaluation", got)
		}
	})
	t.Run("LR-14_no_evaluation_before_the_window", func(t *testing.T) {
		h := newHarness(t, memCfg())
		h.start()
		h.doneTasks("b", 10)
		h.lintRedsOf("r", 6)
		entry(h)
		h.advance(time.Hour)
		h.doneTasks("a", 10)
		h.lintRedsOf("n", 6)
		h.advance(evalWindow - 2*time.Hour)
		h.evaluate()
		if got := h.memoryOf(projAlpha); len(got) != 1 || got[0].Evaluations != 0 {
			t.Errorf("memory = %+v, want the entry untouched before its window", got)
		}
	})
	t.Run("LR-14_the_memory_off_judges_no_entry", func(t *testing.T) {
		h := newHarness(t, evalConfig())
		h.start()
		entry(h)
		h.advance(2 * evalWindow)
		h.evaluate()
		if got := h.memoryOf(projAlpha); len(got) != 1 || got[0].Evaluations != 0 {
			t.Errorf("memory = %+v, want it untouched", got)
		}
	})
}

// seedMergedEntry adds a lint lessons entry that merged now.
func (h *harness) seedMergedEntry() {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AddLearnEntry(ctx, model.LearnEntry{Project: projAlpha, Cause: model.RedLint, Rule: memoryRule,
			TaskID: "z0", PR: 7, MergedAt: tx.Now()})
		return err
	})
}
