package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	rateRule  = "gofmt"
	otherRule = "names"
)

// findingAndResult appends a finding of rule and a review result for task id.
func findingAndResult(t *testing.T, s *Store, id model.TaskID, rule, path string) {
	t.Helper()
	d, err := json.Marshal(model.Finding{Rule: rule, Layer: model.LayerCheck, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewFinding, Project: project, TaskID: id,
			Detail: string(d)}); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewResult, Project: project, TaskID: id,
			Attrs: model.Attrs{model.AttrVerdict: "not_ready", model.AttrRound: "1"}})
		return err
	})
}

// TestQL43RuleRates: only tasks created after the merge count, never a check task or a learn task.
func TestQL43RuleRates(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "early")
	findingAndResult(t, s, "early", rateRule, "a.go")
	clk.Advance(time.Hour)
	merged := clk.Now()
	clk.Advance(time.Hour)
	createTasks(t, s, "w1", "w2", "w3", "check")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		learner := task("learner")
		learner.Labels = []string{model.LabelLearn}
		if err := tx.CreateTask(ctx, learner); err != nil {
			return err
		}
		return tx.CreateLearn(ctx, model.LearnTask{TaskID: "check", Project: project,
			Cause: model.ReviewRuleCause(rateRule), Kind: model.LearnCheck})
	})
	findingAndResult(t, s, "w1", rateRule, "one.go")
	findingAndResult(t, s, "w1", rateRule, "two.go")
	findingAndResult(t, s, "w2", otherRule, "other.go")
	findingAndResult(t, s, "check", rateRule, "check.go")
	findingAndResult(t, s, "learner", rateRule, "learner.go")
	to := clk.Now()
	clk.Advance(time.Hour)
	findingAndResult(t, s, "w3", rateRule, "late.go")

	t.Run("QL-43_leaks_are_the_distinct_tasks_with_a_finding_of_the_rule", func(t *testing.T) {
		if n, err := s.RuleTasks(ctx, project, rateRule, merged, to); err != nil || n != 1 {
			t.Errorf("RuleTasks = %d, %v; want 1", n, err)
		}
	})
	t.Run("QL-43_reviewed_are_the_distinct_tasks_with_a_review_result", func(t *testing.T) {
		if n, err := s.ReviewedTasks(ctx, project, merged, to); err != nil || n != 2 {
			t.Errorf("ReviewedTasks = %d, %v; want 2", n, err)
		}
	})
	t.Run("QL-44_the_newest_leaks_name_task_PR_and_path", func(t *testing.T) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "w1", Number: 1}); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultDonePR, PR: 41})
		})
		got, err := s.RuleLeaks(ctx, project, rateRule, merged, to, 1)
		if err != nil {
			t.Fatal(err)
		}
		want := []model.RuleLeak{{TaskID: "w1", PR: 41, Path: "two.go"}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("RuleLeaks (-want +got):\n%s", diff)
		}
	})
	t.Run("QL-43_stats_learn_counts_the_leaking_tasks_since_the_merge_within_one_window", func(t *testing.T) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, task("row")); err != nil {
				return err
			}
			return tx.CreateLearn(ctx, model.LearnTask{TaskID: "row", Project: project,
				Cause: model.ReviewRuleCause(rateRule), Kind: model.LearnCheck, Window: time.Minute})
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.MarkLearnMerged(ctx, "row", "c") })
		clk.Advance(time.Second)
		createTasks(t, s, "n1")
		findingAndResult(t, s, "n1", rateRule, "n.go")
		clk.Advance(time.Hour)
		createTasks(t, s, "n2")
		findingAndResult(t, s, "n2", rateRule, "n.go")
		rows, err := s.LearnRows(ctx, project, clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.TaskID == "row" && (r.After == nil || *r.After != 1) {
				t.Errorf("After = %v, want 1", r.After)
			}
		}
	})
	t.Run("QL-43_a_closed_database_is_an_error", func(t *testing.T) {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RuleTasks(ctx, project, rateRule, merged, to); err == nil {
			t.Error("RuleTasks = nil error")
		}
		if _, err := s.ReviewedTasks(ctx, project, merged, to); err == nil {
			t.Error("ReviewedTasks = nil error")
		}
		if _, err := s.RuleLeaks(ctx, project, rateRule, merged, to, 1); err == nil {
			t.Error("RuleLeaks = nil error")
		}
	})
}

// TestQL42CheckTaskPRNeedsNoLearnedSection: PRLearnCause names no check task, and both kinds of open one count.
func TestQL42CheckTaskPRNeedsNoLearnedSection(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "c1", "f1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for i, k := range map[model.TaskID]model.LearnKind{"c1": model.LearnCheck, "f1": model.LearnFollowUp} {
			if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: i, Project: project,
				Cause: model.ReviewRuleCause(rateRule), Kind: k}); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, model.Run{ID: model.RunID("r" + i), TaskID: i, Number: 1}); err != nil {
				return err
			}
			if err := tx.SetRunResult(ctx, model.RunID("r"+i), model.Result{Kind: model.ResultDonePR, PR: len(i) + int(i[0])}); err != nil {
				return err
			}
		}
		return nil
	})
	t.Run("QL-42_the_PR_of_a_check_task_has_no_learn_cause", func(t *testing.T) {
		for _, id := range []model.TaskID{"c1", "f1"} {
			if cause, err := s.PRLearnCause(ctx, project, len(id)+int(id[0])); err != nil || cause != "" {
				t.Errorf("PRLearnCause of %s = %q, %v; want none", id, cause, err)
			}
		}
	})
	t.Run("QL-44_open_check_tasks_count_first_tasks_and_follow_ups", func(t *testing.T) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			n, err := tx.OpenCheckTasks(ctx, project)
			if n != 2 {
				t.Errorf("OpenCheckTasks = %d, want 2", n)
			}
			return err
		})
	})
}
