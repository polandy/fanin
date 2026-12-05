package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// parkRunaway pauses the task and asks the runaway question; it returns the question ID.
func (e *env) parkRunaway(t *testing.T) string {
	t.Helper()
	e.to(t, "runaway: 2 runs in a row hit \"which db?\"", model.TaskPaused)
	var id string
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		opts, err := RunawayOptions(ctx, tx, taskID)
		if err != nil {
			return err
		}
		id, err = tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: taskID, Kind: model.QuestionStuck, AllowText: true,
			Question: "t1 is parked", Options: opts, Recommended: RunawayRecommended})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// see SCENARIOS AW-40
func TestRunawayAnswers(t *testing.T) {
	t.Run("AW-40_redirect_queues_the_task_with_the_text", func(t *testing.T) {
		e := newEnv(t)
		q := e.parkRunaway(t)
		if _, err := e.svc.AnswerText(context.Background(), taskID, "", "use sqlite", Ref{QuestionID: q}); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, taskID).State; got != model.TaskQueued {
			t.Errorf("state = %s, want queued", got)
		}
		if got := e.events(t, model.EventTaskResumed); len(got) != 1 || !strings.Contains(got[0], "use sqlite") {
			t.Errorf("task_resumed = %q, want one naming the text", got)
		}
	})
	t.Run("AW-40_redirect_without_text_is_refused", func(t *testing.T) {
		e := newEnv(t)
		q := e.parkRunaway(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "2", Ref{QuestionID: q}); !errors.Is(err, ErrInvalidAnswer) {
			t.Errorf("err = %v, want ErrInvalidAnswer", err)
		}
		if got := e.task(t, taskID).State; got != model.TaskPaused {
			t.Errorf("state = %s, want paused", got)
		}
	})
	t.Run("AW-40_cancel_cancels_the_task", func(t *testing.T) {
		e := newEnv(t)
		q := e.parkRunaway(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{QuestionID: q}); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, taskID).State; got != model.TaskCanceled {
			t.Errorf("state = %s, want canceled", got)
		}
	})
	t.Run("AW-40_fanin_never_auto_answers_it", func(t *testing.T) {
		e := newEnv(t)
		q := e.parkRunaway(t)
		if err := e.svc.AutoAnswer(context.Background(), q); !errors.Is(err, ErrAutoRefused) {
			t.Errorf("AutoAnswer = %v, want ErrAutoRefused", err)
		}
	})
}
