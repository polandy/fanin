package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// learnRed appends a red gate verdict of cause c for task id with PR pr and summary text.
func learnRed(t *testing.T, s *Store, id model.TaskID, pr int, c model.RedCause, text string) {
	t.Helper()
	v := model.GateVerdict{Gate: rcGate, State: model.VerdictRed, PR: pr, Cause: string(c), Summary: text}
	detail, attrs, err := v.Record()
	if err != nil {
		t.Fatal(err)
	}
	attrs[model.AttrRedCause] = string(c)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, TaskID: id,
			Detail: detail, Attrs: attrs})
		return err
	})
}

// TestLR1LearnRows: a learn row is created with its task, read per cause and listed newest first with its task's state
// and the PR its run reported; a merge records the commit once (SCENARIOS LR-1, LR-5, LR-9).
func TestLR1LearnRows(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "l1", "l2")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: "l1", Project: project, Cause: model.RedLint, Count: 5,
			Threshold: 5, Window: 7 * 24 * time.Hour, Dropped: 1}); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "l1", Number: 1}); err != nil {
			return err
		}
		return tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultDonePR, PR: 41})
	})
	clk.Advance(time.Hour)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateLearn(ctx, model.LearnTask{TaskID: "l2", Project: project, Cause: model.RedTest, Count: 6,
			Threshold: 5, Window: time.Hour})
	})
	got, err := s.LearnOf(ctx, project, model.RedLint)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.LearnRow{{LearnTask: model.LearnTask{TaskID: "l1", Project: project, Cause: model.RedLint,
		Count: 5, Threshold: 5, Window: 7 * 24 * time.Hour, Dropped: 1, CreatedAt: t0, Kind: model.LearnFix},
		State: model.TaskQueued, PR: 41}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("LearnOf (-want +got):\n%s", diff)
	}
	if cause, err := s.PRLearnCause(ctx, project, 41); err != nil || cause != model.RedLint {
		t.Errorf("PRLearnCause(41) = %q, %v; want lint", cause, err)
	}
	if cause, err := s.PRLearnCause(ctx, project, 7); err != nil || cause != "" {
		t.Errorf("PRLearnCause(7) = %q, %v; want none", cause, err)
	}

	clk.Advance(time.Hour)
	merged := clk.Now()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.MarkLearnMerged(ctx, "l1", "abc123") })
	clk.Advance(time.Hour)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.MarkLearnMerged(ctx, "l1", "later") })
	learnRed(t, s, "t9", 50, model.RedLint, "lint again")
	learnRed(t, s, "t9", 50, model.RedTest, "a test")
	rows, err := s.LearnRows(ctx, "", clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].TaskID != "l2" || rows[1].TaskID != "l1" {
		t.Fatalf("LearnRows = %+v, want l2 then l1", rows)
	}
	if rows[0].After != nil {
		t.Errorf("l2 After = %d, want nil before its merge", *rows[0].After)
	}
	l1 := rows[1]
	if l1.MergeCommit != "abc123" || !l1.MergedAt.Equal(merged) || l1.After == nil || *l1.After != 1 {
		t.Errorf("l1 = %+v, want merge abc123 at %v and one lint red after it", l1, merged)
	}
	if other, err := s.LearnRows(ctx, "beta", clk.Now()); err != nil || len(other) != 0 {
		t.Errorf("LearnRows(beta) = %v, %v; want none", other, err)
	}
}

// TestLR1CreateLearnRefusesNoLessonCause: infra and other never get a learn row.
func TestLR1CreateLearnRefusesNoLessonCause(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "l1")
	err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		return tx.CreateLearn(ctx, model.LearnTask{TaskID: "l1", Project: project, Cause: model.RedInfra})
	})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("CreateLearn(infra) = %v, want ErrInvalid", err)
	}
}

// TestLR4RedEvidence: the newest n red verdicts of one cause in the window, newest first, with PR and text.
func TestLR4RedEvidence(t *testing.T) {
	s, clk := newStore(t)
	from := clk.Now()
	for i, text := range []string{"first", "second", "third"} {
		clk.Advance(time.Minute)
		learnRed(t, s, model.TaskID("t"+string(rune('1'+i))), 10+i, model.RedCoverage, text)
		learnRed(t, s, "x", 99, model.RedLint, "not this cause")
	}
	got, err := s.RedEvidence(context.Background(), project, model.RedCoverage, from, clk.Now(), 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.RedEvidence{
		{TaskID: "t3", PR: 12, Text: "coverage third", At: from.Add(3 * time.Minute)},
		{TaskID: "t2", PR: 11, Text: "coverage second", At: from.Add(2 * time.Minute)},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("RedEvidence (-want +got):\n%s", diff)
	}
}

// TestLR1LearnClosedStore: an unreadable store is an error, never an empty list.
func TestLR1LearnClosedStore(t *testing.T) {
	s, clk := newStore(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.LearnOf(ctx, project, model.RedLint); err == nil {
		t.Error("LearnOf on a closed store = nil error")
	}
	if _, err := s.LearnRows(ctx, "", clk.Now()); err == nil {
		t.Error("LearnRows on a closed store = nil error")
	}
	if _, err := s.PRLearnCause(ctx, project, 1); err == nil {
		t.Error("PRLearnCause on a closed store = nil error")
	}
	if _, err := s.RedEvidence(ctx, project, model.RedLint, clk.Now(), clk.Now(), 1); err == nil {
		t.Error("RedEvidence on a closed store = nil error")
	}
}

// TestLR11LearnVerdictsAndCounts: a verdict, its lineage and the evaluation count round-trip through the learn row;
// merged rows are listed oldest merge first and tasks are counted without the learn tasks (SCENARIOS LR-11, LR-12).
func TestLR11LearnVerdictsAndCounts(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "l1", "l2", "w1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: "l1", Project: project, Cause: model.RedLint, Count: 5,
			Threshold: 5, Window: time.Hour}); err != nil {
			return err
		}
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: "l2", Project: project, Cause: model.RedLint, Count: 5,
			Threshold: 5, Window: time.Hour, Kind: model.LearnFollowUp, Parent: "l1"}); err != nil {
			return err
		}
		return tx.MarkLearnMerged(ctx, "l1", "abc")
	})
	if rows, err := s.LearnMerged(ctx, project); err != nil || len(rows) != 1 || rows[0].TaskID != "l1" ||
		rows[0].Kind != model.LearnFix || rows[0].Verdict != "" {
		t.Fatalf("LearnMerged = %+v, %v; want the merged fix l1 without a verdict", rows, err)
	}
	clk.Advance(time.Hour)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetLearnVerdict(ctx, "l1", model.VerdictInconclusive, 1)
	})
	rows, err := s.LearnOf(ctx, project, model.RedLint)
	if err != nil || len(rows) != 2 {
		t.Fatalf("LearnOf = %+v, %v", rows, err)
	}
	if rows[0].Verdict != model.VerdictInconclusive || rows[0].Evaluations != 1 || !rows[0].EvaluatedAt.Equal(clk.Now()) ||
		rows[1].Kind != model.LearnFollowUp || rows[1].Parent != "l1" {
		t.Errorf("rows = %+v, want l1 inconclusive once and l2 a follow-up of l1", rows)
	}
	err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		return tx.SetLearnVerdict(ctx, "w1", model.VerdictEffective, 0)
	})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("SetLearnVerdict(task without a learn row) = %v, want ErrNotFound", err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		tk := task("l3")
		tk.Labels = []string{model.LabelLearn}
		return tx.CreateTask(ctx, tk)
	})
	n, err := s.TasksCreated(ctx, project, t0.Add(-time.Hour), clk.Now())
	if err != nil || n != 3 {
		t.Errorf("TasksCreated = %d, %v; want the 3 tasks that are not labelled learn", n, err)
	}
	if n, err := s.TasksCreated(ctx, project, clk.Now(), clk.Now().Add(time.Hour)); err != nil || n != 0 {
		t.Errorf("TasksCreated after = %d, %v; want 0 (from is exclusive)", n, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LearnMerged(ctx, project); err == nil {
		t.Error("LearnMerged on a closed store = nil error")
	}
	if _, err := s.TasksCreated(ctx, project, t0, clk.Now()); err == nil {
		t.Error("TasksCreated on a closed store = nil error")
	}
}

// TestLR10InterventionCause: an owner_intervened kind is a learn cause; its row counts the interventions after the
// merge and an unknown kind is refused (SCENARIOS LR-10).
func TestLR10InterventionCause(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "l1", "l2")
	cause := model.RedCause(model.InterventionHoldAdd)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateLearn(ctx, model.LearnTask{TaskID: "l1", Project: project, Cause: cause, Count: 3,
			Threshold: 3, Window: time.Hour})
	})
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		return tx.CreateLearn(ctx, model.LearnTask{TaskID: "l2", Project: project, Cause: "not-a-cause"})
	})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("CreateLearn(bogus) = %v, want ErrInvalid", err)
	}
	intervene := func(kind string) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerIntervened, Project: project, TaskID: "l1",
				Attrs: model.Attrs{model.AttrKind: kind}})
			return err
		})
	}
	from := clk.Now().Add(-time.Minute)
	intervene(model.InterventionHoldAdd)
	intervene(model.InterventionTaskResume)
	got, err := s.Interventions(ctx, project, from, clk.Now().Add(time.Minute))
	if err != nil || len(got) != 2 || got[0].Kind != model.InterventionHoldAdd || got[0].TaskID != "l1" {
		t.Fatalf("Interventions = %+v, %v; want both, oldest first", got, err)
	}
	if other, err := s.Interventions(ctx, "beta", from, clk.Now().Add(time.Minute)); err != nil || len(other) != 0 {
		t.Errorf("Interventions(beta) = %v, %v; want none", other, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.MarkLearnMerged(ctx, "l1", "abc123") })
	clk.Advance(time.Minute)
	intervene(model.InterventionHoldAdd)
	rows, err := s.LearnRows(ctx, project, clk.Now())
	if err != nil || len(rows) == 0 || rows[len(rows)-1].After == nil || *rows[len(rows)-1].After != 1 {
		t.Errorf("LearnRows = %+v, %v; want one intervention after the merge", rows, err)
	}
}

// TestLR14EntryEvaluationAndCauseCount: an entry's evaluation count and judged time round-trip, an unknown entry is
// ErrNotFound, and CauseCount counts reds of a cause in a span (SCENARIOS LR-14, LR-11).
func TestLR14EntryEvaluationAndCauseCount(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	var id int64
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		id, err = tx.AddLearnEntry(ctx, model.LearnEntry{Project: project, Cause: model.RedLint, Rule: "r", TaskID: "t", PR: 1,
			MergedAt: tx.Now()})
		return err
	})
	clk.Advance(time.Hour)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetLearnEntryEvaluation(ctx, project, id, 2, false)
	})
	got, err := s.LearnEntries(ctx, project)
	if err != nil || len(got) != 1 || got[0].Evaluations != 2 || !got[0].EvaluatedAt.IsZero() {
		t.Fatalf("entries = %+v, %v; want two inconclusive evaluations and no judged time", got, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetLearnEntryEvaluation(ctx, project, id, 2, true)
	})
	if got, _ := s.LearnEntries(ctx, project); !got[0].EvaluatedAt.Equal(clk.Now()) {
		t.Errorf("EvaluatedAt = %v, want %v", got[0].EvaluatedAt, clk.Now())
	}
	err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		return tx.SetLearnEntryEvaluation(ctx, project, id+99, 1, false)
	})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("SetLearnEntryEvaluation(unknown) = %v, want ErrNotFound", err)
	}
	from := clk.Now()
	clk.Advance(time.Minute)
	learnRed(t, s, "t1", 1, model.RedLint, "a")
	learnRed(t, s, "t2", 2, model.RedTest, "b")
	if n, err := s.CauseCount(ctx, project, model.RedLint, from, clk.Now()); err != nil || n != 1 {
		t.Errorf("CauseCount(lint) = %d, %v; want 1", n, err)
	}
}

// TestLR17LastLabeled: the newest task of a project carrying a label is read in and out of a transaction; none is
// reported as such (SCENARIOS LR-17).
func TestLR17LastLabeled(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	if _, ok, err := s.LastLabeled(ctx, project, labelCurate); err != nil || ok {
		t.Fatalf("LastLabeled on an empty store = %v, %v; want none", ok, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, id := range []model.TaskID{"c1", "o1", "c2"} {
			task := model.Task{ID: id, Project: project, Title: string(id), Shape: model.ShapePR}
			if id != "o1" {
				task.Labels = []string{model.LabelLearn, labelCurate}
			}
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
			clk.Advance(time.Minute)
		}
		return nil
	})
	got, ok, err := s.LastLabeled(ctx, project, labelCurate)
	if err != nil || !ok || got.ID != "c2" {
		t.Errorf("LastLabeled = %+v, %v, %v; want c2", got.ID, ok, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		got, ok, err := tx.LastLabeled(ctx, project, labelCurate)
		if err != nil || !ok || got.ID != "c2" {
			t.Errorf("Tx.LastLabeled = %+v, %v, %v; want c2", got.ID, ok, err)
		}
		return nil
	})
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.LastLabeled(dead, project, labelCurate); err == nil {
		t.Error("LastLabeled on a dead context = nil error, want one")
	}
}

// labelCurate is the curate task's label, as internal/learn names it.
const labelCurate = "curate"

// TestLR24PRLearnLabelled: see SCENARIOS LR-24. The open task of a PR is read by its label, with or without a learn row.
func TestLR24PRLearnLabelled(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "cur", "plain")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for i, id := range []model.TaskID{"cur", "plain"} {
			if err := tx.CreateRun(ctx, model.Run{ID: model.RunID("r" + id), TaskID: id, Number: 1}); err != nil {
				return err
			}
			if err := tx.SetRunResult(ctx, model.RunID("r"+id), model.Result{Kind: model.ResultDonePR, PR: 50 + i}); err != nil {
				return err
			}
		}
		return nil
	})
	if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET labels = '["learn"]' WHERE id = 'cur'`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		pr   int
		want bool
	}{{"LR-24_a_labelled_task_without_a_row", 50, true}, {"LR-24_an_unlabelled_task", 51, false},
		{"LR-24_no_task", 99, false}} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := s.PRLearnLabelled(ctx, project, tc.pr); err != nil || got != tc.want {
				t.Errorf("PRLearnLabelled(%d) = %v, %v; want %v", tc.pr, got, err, tc.want)
			}
		})
	}
	t.Run("LR-24_a_finished_task_is_not_open", func(t *testing.T) {
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET state = ? WHERE id = 'cur'`, string(model.TaskDone)); err != nil {
			t.Fatal(err)
		}
		if got, err := s.PRLearnLabelled(ctx, project, 50); err != nil || got {
			t.Errorf("PRLearnLabelled = %v, %v; want false", got, err)
		}
	})
	t.Run("LR-24_an_unreadable_store_is_an_error", func(t *testing.T) {
		s2, _ := newStore(t)
		if err := s2.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s2.PRLearnLabelled(ctx, project, 1); err == nil {
			t.Error("PRLearnLabelled on a closed store = nil error")
		}
	})
}
