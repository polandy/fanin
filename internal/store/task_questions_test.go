package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestTaskQuestionsListsTheHistory covers the question history of UI-10: every question of one task, oldest first,
// with its answer and who answered it (see SCENARIOS UI-10).
func TestTaskQuestionsListsTheHistory(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1", "t2")
	ids := map[string]string{}
	for _, name := range []string{"owner", "pane", "open"} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			id, err := tx.AskQuestion(ctx, question("t1"))
			ids[name] = id
			return err
		})
		clk.Advance(time.Second)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.AskQuestion(ctx, question("t2")); err != nil {
			return err
		}
		if err := tx.AnswerQuestion(ctx, ids["owner"], "ship it", model.AnsweredByOwner); err != nil {
			return err
		}
		return tx.AnswerQuestion(ctx, ids["pane"], "after the audit", model.AnsweredByPane)
	})
	got, err := s.TaskQuestions(ctx, "t1")
	if err != nil {
		t.Fatalf("TaskQuestions: %v", err)
	}
	type row struct {
		ID, Answer string
		By         model.AnsweredBy
	}
	var rows []row
	for _, q := range got {
		rows = append(rows, row{q.ID, q.Answer, q.AnsweredBy})
	}
	want := []row{{ids["owner"], "ship it", model.AnsweredByOwner}, {ids["pane"], "after the audit", model.AnsweredByPane},
		{ids["open"], "", ""}}
	if d := cmp.Diff(want, rows); d != "" {
		t.Errorf("UI-10 questions of t1, oldest first (-want +got):\n%s", d)
	}
	if none, err := s.TaskQuestions(ctx, "t9"); err != nil || len(none) != 0 {
		t.Errorf("TaskQuestions(t9) = %v, %v; want none and no error", none, err)
	}
}

func TestAnswerQuestionNeedsAKnownAnswerer(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	q := question("t1")
	q.ID = "q1"
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return second(tx.AskQuestion(ctx, q)) })
	for _, by := range []model.AnsweredBy{"", "someone"} {
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.AnswerQuestion(ctx, "q1", "ship it", by)
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("AnswerQuestion by %q: %v, want ErrInvalid", by, err)
		}
	}
}

func TestTaskQuestionsFailsOnAClosedStore(t *testing.T) {
	s, _ := newStore(t)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TaskQuestions(context.Background(), "t1"); err == nil {
		t.Error("TaskQuestions on a closed store succeeded, want an error")
	}
}
