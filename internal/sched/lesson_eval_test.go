package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func checkConfig(limit int) config.Config {
	cfg := qualityConfig(2, limit)
	cfg.Projects[0].Lessons.Window = config.Duration(evalWindow)
	return cfg
}

// checkRow creates the finished check task id of ruleGofmt with its learn row of kind and parent, merged now.
func (h *harness) checkRow(id model.TaskID, kind model.LearnKind, parent model.TaskID) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "check: enforce " + ruleGofmt,
			Shape: model.ShapePR, State: model.TaskDone, PR: 7}); err != nil {
			return err
		}
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: id, Project: projAlpha,
			Cause: model.ReviewRuleCause(ruleGofmt), Count: 2, Threshold: 2, Window: evalWindow, Kind: kind,
			Parent: parent}); err != nil {
			return err
		}
		return tx.MarkLearnMerged(ctx, id, "c-"+string(id))
	})
}

// reviewedTasks creates n tasks after the merge, each with a review result and, with leak, a finding of ruleGofmt.
func (h *harness) reviewedTasks(prefix string, n int, leak bool) {
	h.t.Helper()
	d, err := json.Marshal(model.Finding{Rule: ruleGofmt, Layer: model.LayerCheck, Path: "lesson.go"})
	if err != nil {
		h.t.Fatal(err)
	}
	for i := range n {
		id := model.TaskID(fmt.Sprintf("%s%d", prefix, i))
		h.addTask(model.Task{ID: id, State: model.TaskDone})
		evs := []model.Event{{Type: model.EventReviewResult, Project: projAlpha, TaskID: id,
			Attrs: model.Attrs{model.AttrVerdict: "not_ready", model.AttrRound: "1"}}}
		if leak {
			evs = append(evs, model.Event{Type: model.EventReviewFinding, Project: projAlpha, TaskID: id,
				Detail: string(d)})
		}
		h.appendEvents(evs...)
	}
}

// checkVerdictOf is the verdict and evaluation count recorded on check task id.
func (h *harness) checkVerdictOf(id model.TaskID) (model.LearnVerdict, int) {
	h.t.Helper()
	rows, err := h.st.ChecksMerged(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, r := range rows {
		if r.TaskID == id {
			return r.Verdict, r.Evaluations
		}
	}
	h.t.Fatalf("no merged check row %s in %+v", id, rows)
	return "", 0
}

func (h *harness) checkRows() []model.LearnRow {
	h.t.Helper()
	return h.learnRows(model.ReviewRuleCause(ruleGofmt))
}

// judged starts a harness with a merged check row, then leaks tasks and clean ones, and passes one window.
func judged(t *testing.T, cfg config.Config, kind model.LearnKind, leaks, clean int) *harness {
	t.Helper()
	h := newHarness(t, cfg)
	h.start()
	parent := model.TaskID("")
	if kind == model.LearnFollowUp {
		parent = "c0"
	}
	h.checkRow("c1", kind, parent)
	h.advance(time.Hour)
	h.reviewedTasks("leak", leaks, true)
	h.reviewedTasks("clean", clean, false)
	h.advance(evalWindow)
	return h
}

func TestCheckEvaluation(t *testing.T) {
	parallel(t)
	t.Run("QL-43_not_due_before_one_window", func(t *testing.T) {
		h := newHarness(t, checkConfig(3))
		h.start()
		h.checkRow("c1", model.LearnCheck, "")
		h.advance(time.Hour)
		h.reviewedTasks("leak", 2, true)
		h.advance(evalWindow - 2*time.Hour)
		h.evaluate()
		if v, n := h.checkVerdictOf("c1"); v != "" || n != 0 {
			t.Errorf("verdict = %q (%d), want none", v, n)
		}
	})
	t.Run("QL-44_two_leaking_tasks_queue_the_follow_up_once", func(t *testing.T) {
		h := judged(t, checkConfig(3), model.LearnCheck, 2, 0)
		h.evaluate()
		h.evaluate()
		if v, _ := h.checkVerdictOf("c1"); v != model.VerdictIneffective {
			t.Errorf("verdict = %q, want ineffective", v)
		}
		rows := h.checkRows()
		if len(rows) != 2 || rows[1].Kind != model.LearnFollowUp || rows[1].Parent != "c1" || rows[1].Count != 2 {
			t.Fatalf("learn rows = %+v, want c1 and its follow-up", rows)
		}
		task := h.task(rows[1].TaskID)
		if task.Title != "check: close the gaps of "+ruleGofmt || task.Priority != model.PriorityHigh || !task.OwnerTask {
			t.Errorf("follow-up = %+v", task)
		}
		for _, want := range []string{ruleGofmt, "c1", "PR #7", "data", "```\n- task leak", ": lesson.go"} {
			if !strings.Contains(task.Prompt, want) {
				t.Errorf("prompt %q lacks %q", task.Prompt, want)
			}
		}
	})
	t.Run("QL-44_at_the_auto_task_limit_nothing_is_queued_and_the_row_stays_unjudged", func(t *testing.T) {
		h := newHarness(t, checkConfig(1))
		h.start()
		h.checkRow("c1", model.LearnCheck, "")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "c-open", Project: projAlpha, Title: "check: enforce x",
				Shape: model.ShapePR, State: model.TaskBacklog}); err != nil {
				return err
			}
			return tx.CreateLearn(ctx, model.LearnTask{TaskID: "c-open", Project: projAlpha,
				Cause: model.ReviewRuleCause("x"), Kind: model.LearnCheck, Window: evalWindow})
		})
		h.advance(time.Hour)
		h.reviewedTasks("leak", 2, true)
		h.advance(evalWindow)
		h.evaluate()
		if v, _ := h.checkVerdictOf("c1"); v != "" {
			t.Errorf("verdict = %q, want unjudged", v)
		}
		if got := len(h.checkRows()); got != 1 {
			t.Errorf("learn rows = %d, want 1", got)
		}
	})
	t.Run("QL-44_an_ineffective_follow_up_writes_one_note_and_no_task", func(t *testing.T) {
		h := judged(t, checkConfig(3), model.LearnFollowUp, 2, 0)
		h.evaluate()
		h.evaluate()
		h.until(func() bool { return len(h.nt.sent()) > 0 })
		want := "alpha: the check for the review rule gofmt did not stop the finding twice. No answer needed."
		if got := h.nt.sent(); len(got) != 1 || got[0].Text != want {
			t.Errorf("notes = %+v, want %q once", got, want)
		}
		if got := len(h.checkRows()); got != 1 {
			t.Errorf("learn rows = %d, want 1", got)
		}
	})
	t.Run("QL-44_a_failed_note_keeps_the_verdict", func(t *testing.T) {
		h := newHarness(t, checkConfig(3))
		h.nt.err = errors.New("notify down")
		h.start()
		h.checkRow("c1", model.LearnFollowUp, "c0")
		h.advance(time.Hour)
		h.reviewedTasks("leak", 2, true)
		h.advance(evalWindow)
		h.evaluate()
		h.until(func() bool { return len(h.nt.sent()) > 0 })
		if v, _ := h.checkVerdictOf("c1"); v != model.VerdictIneffective {
			t.Errorf("verdict = %q, want ineffective", v)
		}
	})
	t.Run("QL-44_a_leak_that_looks_like_a_secret_is_left_out_of_the_text", func(t *testing.T) {
		text, dropped := gapsText(model.LearnRow{LearnTask: model.LearnTask{TaskID: "c1"}}, ruleGofmt, 2,
			[]model.RuleLeak{{TaskID: "t1", Path: "aB3dE6gH9jK2mN5pQ8sT1vW4yZ7aB3dE6gH9jK2m"}, {TaskID: "t2", Path: "b.go"}})
		if dropped != 1 || strings.Contains(text, "task t1") || !strings.Contains(text, "- task t2, PR #0: b.go") {
			t.Errorf("dropped %d, text %q", dropped, text)
		}
	})
	t.Run("QL-43_thirty_clean_reviewed_tasks_are_effective", func(t *testing.T) {
		h := judged(t, checkConfig(3), model.LearnCheck, 0, 30)
		h.evaluate()
		if v, _ := h.checkVerdictOf("c1"); v != model.VerdictEffective {
			t.Errorf("verdict = %q, want effective", v)
		}
	})
	t.Run("QL-43_too_few_reviewed_tasks_are_inconclusive", func(t *testing.T) {
		h := judged(t, checkConfig(3), model.LearnCheck, 0, 1)
		h.evaluate()
		if v, n := h.checkVerdictOf("c1"); v != model.VerdictInconclusive || n != 1 {
			t.Errorf("verdict = %q (%d), want inconclusive (1)", v, n)
		}
	})
	t.Run("QL-43_a_failing_store_read_leaves_the_row_as_it_was", func(t *testing.T) {
		h, q := queryFaulted(t, checkConfig(3))
		h.start()
		h.checkRow("c1", model.LearnCheck, "")
		h.advance(time.Hour)
		h.reviewedTasks("leak", 2, true)
		h.advance(evalWindow - 2*time.Hour)
		q.set("json_extract(e.detail", 0)
		h.advance(2 * time.Hour)
		h.evaluate()
		q.set("", 0)
		if v, n := h.checkVerdictOf("c1"); v != "" || n != 0 {
			t.Errorf("verdict = %q (%d), want none", v, n)
		}
	})
	t.Run("QL-43_a_project_without_quality_is_not_read", func(t *testing.T) {
		h := judged(t, mergeConfig(), model.LearnCheck, 2, 0)
		h.evaluate()
		if v, _ := h.checkVerdictOf("c1"); v != "" {
			t.Errorf("verdict = %q, want none", v)
		}
	})
	t.Run("QL-43_the_fix_evaluation_leaves_a_check_row_alone", func(t *testing.T) {
		cfg := evalConfig()
		h := judged(t, cfg, model.LearnCheck, 2, 0)
		h.evaluate()
		if v, _ := h.checkVerdictOf("c1"); v != "" {
			t.Errorf("verdict = %q, want none without quality", v)
		}
	})
}
