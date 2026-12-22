package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// toolQuestion is a fanin_ask question of run r1 with ship (recommended) and wait.
func toolQuestion(text bool) model.OwnerQuestion {
	return model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, RunID: runID, Kind: model.QuestionTool, AllowText: text,
		Question: "alpha: ship the cache now?", Options: []model.Option{{Label: optShip}, {Label: optWait}}}
}

func (e *env) askRun(t *testing.T, q model.OwnerQuestion) string {
	t.Helper()
	id, err := e.svc.AskRun(context.Background(), q)
	if err != nil {
		t.Fatalf("AskRun: %v", err)
	}
	return id
}

// waitAsync waits for question id in the background; the result arrives on the returned channel.
func (e *env) waitAsync(id string) <-chan waited {
	ch := make(chan waited, 1)
	go func() {
		q, err := e.svc.WaitAnswer(context.Background(), id)
		ch <- waited{q, err}
	}()
	return ch
}

type waited struct {
	q   model.OwnerQuestion
	err error
}

func TestAskRun(t *testing.T) {
	t.Run("AW-24_tool_question_is_stored_and_moves_the_task_to_needs_owner", func(t *testing.T) {
		e := newEnv(t)
		id := e.askRun(t, toolQuestion(false))
		q, err := e.st.Question(context.Background(), id)
		if err != nil || q.Kind != model.QuestionTool || q.RunID != runID || q.Answer != "" {
			t.Errorf("question %+v %v, want an open tool question of %s", q, err, runID)
		}
		if got := e.state(t); got != model.TaskNeedsOwner {
			t.Errorf("task state %s, want %s", got, model.TaskNeedsOwner)
		}
	})
	t.Run("AW-24_same_question_again_waits_on_the_open_one", func(t *testing.T) {
		e := newEnv(t)
		first := e.askRun(t, toolQuestion(false))
		if again := e.askRun(t, toolQuestion(false)); again != first {
			t.Errorf("second AskRun = %q, want the open question %q", again, first)
		}
		if n := len(e.events(t, model.EventQuestionAsked)); n != 1 {
			t.Errorf("%d question_asked events, want 1", n)
		}
	})
	t.Run("AW-24_another_question_supersedes_the_open_one", func(t *testing.T) {
		e := newEnv(t)
		first := e.askRun(t, toolQuestion(false))
		other := toolQuestion(true)
		other.Question = "alpha: which cache?"
		second := e.askRun(t, other)
		q, err := e.st.Question(context.Background(), first)
		if err != nil || second == first || q.Answer != SupersededQuestionAnswer || q.AnsweredBy != model.AnsweredByFanin {
			t.Errorf("first question %+v %v, want closed by fanin with %q", q, err, SupersededQuestionAnswer)
		}
	})
	t.Run("AW-43_a_canceled_run_cannot_ask_after_the_resume", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.ResumeTask(context.Background(), taskID, stuckWhy); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AskRun(context.Background(), toolQuestion(false)); !errors.Is(err, ErrStaleRun) {
			t.Fatalf("AskRun of the canceled run = %v, want ErrStaleRun", err)
		}
		if n := len(e.events(t, model.EventQuestionAsked)); n != 0 {
			t.Errorf("%d question_asked events, want none", n)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task state %s, want still %s", got, model.TaskQueued)
		}
	})
	t.Run("SP-31_a_question_of_a_replaced_run_is_refused_and_filed_nowhere", func(t *testing.T) {
		e := newEnv(t)
		err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: taskID, Number: 2})
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AskRun(context.Background(), toolQuestion(false)); !errors.Is(err, ErrStaleRun) {
			t.Fatalf("AskRun of the replaced run = %v, want ErrStaleRun", err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions of %s = %v, want none", taskID, qs)
		}
	})
	t.Run("invalid_question_writes_nothing", func(t *testing.T) {
		e := newEnv(t)
		q := toolQuestion(false)
		q.Options = q.Options[:1]
		if _, err := e.svc.AskRun(context.Background(), q); !errors.Is(err, model.ErrInvalidQuestion) {
			t.Fatalf("AskRun with one option = %v, want ErrInvalidQuestion", err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task state %s, want still %s", got, model.TaskRunning)
		}
	})
}

func TestWaitAnswer(t *testing.T) {
	ctx := context.Background()
	t.Run("AW-24_option_answer_reaches_the_waiting_worker", func(t *testing.T) {
		e := newEnv(t)
		id := e.askRun(t, toolQuestion(false))
		ch := e.waitAsync(id)
		d, err := e.svc.Answer(ctx, taskID, "2", Ref{QuestionID: id})
		if err != nil {
			t.Fatalf("Answer: %v", err)
		}
		if d.Mode != DeliverPrompt || d.Option != 2 || d.Text != optWait {
			t.Errorf("delivery %+v, want option 2 %q", d, optWait)
		}
		got := <-ch
		if got.err != nil || got.q.Answer != optWait || got.q.AnsweredBy != model.AnsweredByOwner {
			t.Errorf("WaitAnswer = %+v %v, want %q by the owner", got.q, got.err, optWait)
		}
		if s := e.state(t); s != model.TaskRunning {
			t.Errorf("task state %s, want %s", s, model.TaskRunning)
		}
	})
	t.Run("AW-25_free_text_answer_reaches_the_waiting_worker", func(t *testing.T) {
		e := newEnv(t)
		id := e.askRun(t, toolQuestion(true))
		if _, err := e.svc.AnswerText(ctx, taskID, "", "use redis", Ref{QuestionID: id}); err != nil {
			t.Fatalf("AnswerText: %v", err)
		}
		q, err := e.svc.WaitAnswer(ctx, id)
		if err != nil || q.Answer != "use redis" || q.AnsweredBy != model.AnsweredByOwner {
			t.Errorf("WaitAnswer = %+v %v, want the free text by the owner", q, err)
		}
	})
	t.Run("AW-25_free_text_refused_without_allow_text", func(t *testing.T) {
		e := newEnv(t)
		id := e.askRun(t, toolQuestion(false))
		if _, err := e.svc.Answer(ctx, taskID, "use redis", Ref{QuestionID: id}); !errors.Is(err, ErrInvalidAnswer) {
			t.Fatalf("Answer with text = %v, want ErrInvalidAnswer", err)
		}
		q, err := e.st.Question(ctx, id)
		if err != nil || q.Answer != "" {
			t.Errorf("question %+v %v, want still open", q, err)
		}
	})
	t.Run("AW-26_answer_to_a_closed_question_is_stale", func(t *testing.T) {
		e := newEnv(t)
		id := e.askRun(t, toolQuestion(false))
		if _, err := e.svc.AnsweredInPane(ctx, runID); err != nil {
			t.Fatal(err)
		}
		q, err := e.svc.WaitAnswer(ctx, id)
		if err != nil || q.AnsweredBy != model.AnsweredByPane || q.Answer != AnsweredInPaneAnswer {
			t.Errorf("WaitAnswer = %+v %v, want closed by fanin", q, err)
		}
		_, err = e.svc.Answer(ctx, taskID, "1", Ref{QuestionID: id})
		if !errors.Is(err, ErrStaleAnswer) {
			t.Fatalf("Answer to a closed question = %v, want ErrStaleAnswer", err)
		}
		if len(e.del.got) != 0 {
			t.Errorf("delivered %v, want nothing", e.del.got)
		}
	})
	t.Run("AW-27_worker_ends_while_the_question_is_open", func(t *testing.T) {
		e := newEnv(t)
		id := e.askRun(t, toolQuestion(false))
		ch := e.waitAsync(id)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, runID, model.RunFailed, "pane gone")
		}); err != nil {
			t.Fatal(err)
		}
		got := <-ch
		if got.err != nil || got.q.AnsweredBy != model.AnsweredByFanin || !strings.HasPrefix(got.q.Answer, store.RunEndedAnswer) {
			t.Errorf("WaitAnswer = %+v %v, want closed with %q", got.q, got.err, store.RunEndedAnswer)
		}
		if _, err := e.svc.Answer(ctx, taskID, "1", Ref{QuestionID: id}); !errors.Is(err, ErrStaleAnswer) {
			t.Errorf("Answer after the worker ended = %v, want ErrStaleAnswer", err)
		}
	})
	t.Run("canceled_wait_leaves_the_question_open", func(t *testing.T) {
		e := newEnv(t)
		id := e.askRun(t, toolQuestion(false))
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := e.svc.WaitAnswer(cctx, id); !errors.Is(err, context.Canceled) {
			t.Fatalf("WaitAnswer on a canceled context = %v, want context.Canceled", err)
		}
		q, err := e.st.Question(ctx, id)
		if err != nil || q.Answer != "" {
			t.Errorf("question %+v %v, want still open", q, err)
		}
	})
	t.Run("unknown_question_is_not_found", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.WaitAnswer(ctx, unknown); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("WaitAnswer(%q) = %v, want ErrNotFound", unknown, err)
		}
	})
}
