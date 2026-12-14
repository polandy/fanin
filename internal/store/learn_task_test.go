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
		Count: 5, Threshold: 5, Window: 7 * 24 * time.Hour, Dropped: 1, CreatedAt: t0}, State: model.TaskQueued, PR: 41}}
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
