package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// askBlocker opens a review blocker question for t1 and returns its ID.
func (e *env) askBlocker(t *testing.T) string {
	t.Helper()
	var id string
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, RunID: runID, Project: proj,
			Kind: model.QuestionBlocker, AllowText: true, Question: "alpha: the review of PR #42 needs your decision",
			Options: []model.Option{{Label: model.BlockerFix}, {Label: model.BlockerAccept}}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBlockerAnswerNote(t *testing.T) {
	const note = "the nit is fine, ship it"
	ctx := context.Background()
	t.Run("OA-58_blocker_answered_with_a_note_stores_the_note", func(t *testing.T) {
		e := newEnv(t)
		id := e.askBlocker(t)
		if _, err := e.svc.AnswerText(ctx, taskID, "2", note, Ref{QuestionID: id}); err != nil {
			t.Fatalf("AnswerText: %v, want the note accepted as allow_text is true", err)
		}
		q, err := e.st.Question(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if want := model.BlockerAccept + ": " + note; q.Answer != want {
			t.Errorf("answer = %q, want %q", q.Answer, want)
		}
	})
	t.Run("OA-58_a_note_with_an_out_of_range_option_is_refused_and_the_blocker_stays_open", func(t *testing.T) {
		e := newEnv(t)
		id := e.askBlocker(t)
		if _, err := e.svc.AnswerText(ctx, taskID, "3", note, Ref{QuestionID: id}); !errors.Is(err, ErrInvalidAnswer) {
			t.Fatalf("err = %v, want ErrInvalidAnswer", err)
		}
		if got := e.openOf(t, taskID); len(got) != 1 || got[0].ID != id {
			t.Errorf("open questions = %+v, want the blocker", got)
		}
	})
}

func TestParkedUnparkKeepsOpenBlocker(t *testing.T) {
	t.Run("OA-58_unpark_leaves_an_open_blocker_open", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		blocker := e.askBlocker(t)
		e.parkFix(t, model.TaskPaused)
		var parked string
		for _, q := range e.openOf(t, taskID) {
			if q.Kind == model.QuestionParked {
				parked = q.ID
			}
		}
		if _, err := e.svc.Answer(ctx, taskID, "1", Ref{QuestionID: parked}); err != nil {
			t.Fatal(err)
		}
		q, err := e.st.Question(ctx, blocker)
		if err != nil {
			t.Fatal(err)
		}
		if q.Answer != "" || q.AnsweredBy != "" {
			t.Errorf("blocker answer = %q by %q, want it still open", q.Answer, q.AnsweredBy)
		}
		if got := e.openOf(t, taskID); len(got) != 1 || got[0].ID != blocker {
			t.Errorf("open questions = %+v, want only the blocker", got)
		}
	})
}
