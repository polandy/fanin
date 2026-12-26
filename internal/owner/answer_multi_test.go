package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Two open questions and no question ID: refused, listed, nothing recorded (see SCENARIOS OA-53).
func TestOA53AnswerRefusesAmbiguousOpenQuestions(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	perm := e.ask(t, model.QuestionPermission, false)
	dlg := e.ask(t, model.QuestionDialog, false)
	answered := len(e.events(t, model.EventQuestionAnswered))

	_, err := e.svc.Answer(ctx, taskID, "1", Ref{})
	if !errors.Is(err, ErrAmbiguousAnswer) {
		t.Fatalf("Answer = %v, want ErrAmbiguousAnswer", err)
	}
	for _, want := range []string{perm, dlg, string(model.QuestionPermission), string(model.QuestionDialog), optShip,
		optWait, "--question"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	if len(e.del.got) != 0 || len(e.events(t, model.EventQuestionAnswered)) != answered {
		t.Errorf("refused answer sent %v or recorded an answer; want nothing", e.del.got)
	}
	for _, id := range []string{perm, dlg} {
		if q, err := e.st.Question(ctx, id); err != nil || !q.AnsweredAt.IsZero() {
			t.Errorf("question %s = %+v %v, want still open", id, q, err)
		}
	}
}

// A named question is answered alone; the other stays open and the task keeps waiting (see SCENARIOS OA-53).
func TestOA53NamedQuestionLeavesTheOtherOpen(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name  string
		pick  model.QuestionKind
		other model.QuestionKind
	}{
		{"older_permission", model.QuestionPermission, model.QuestionDialog},
		{"newest_dialog", model.QuestionDialog, model.QuestionPermission},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			ids := map[model.QuestionKind]string{}
			ids[model.QuestionPermission] = e.ask(t, model.QuestionPermission, false)
			ids[model.QuestionDialog] = e.ask(t, model.QuestionDialog, false)
			if _, err := e.svc.Answer(ctx, taskID, "1", Ref{QuestionID: ids[tt.pick]}); err != nil {
				t.Fatalf("Answer: %v", err)
			}
			if len(e.del.got) != 1 || e.del.got[0].Question.ID != ids[tt.pick] {
				t.Errorf("deliveries %+v, want one for %s", e.del.got, ids[tt.pick])
			}
			picked, err := e.st.Question(ctx, ids[tt.pick])
			if err != nil || picked.AnsweredBy != model.AnsweredByOwner {
				t.Errorf("picked question = %+v %v, want answered by the owner", picked, err)
			}
			other, err := e.st.Question(ctx, ids[tt.other])
			if err != nil || !other.AnsweredAt.IsZero() {
				t.Errorf("other question = %+v %v, want still open", other, err)
			}
			if got := e.state(t); got != model.TaskNeedsOwner {
				t.Errorf("task state %s, want needs_owner while a question is open", got)
			}
		})
	}
}

// One open question: answered without a question ID, as before (see SCENARIOS OA-53).
func TestOA53SingleOpenQuestionNeedsNoID(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.ask(t, model.QuestionDialog, false)
	if _, err := e.svc.Answer(ctx, taskID, "1", Ref{}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if _, err := e.st.OpenTaskQuestion(ctx, taskID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("open question after the answer: %v, want none", err)
	}
	if got := e.state(t); got != model.TaskRunning {
		t.Errorf("task state %s, want running", got)
	}
}

// askedAgain ends the run of the open question kind and asks a stuck question in its place; it returns the new ID.
func (e *env) askedAgain(t *testing.T, kind model.QuestionKind) string {
	t.Helper()
	e.ask(t, kind, false)
	var id string
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, runID, model.RunWorking, ""); err != nil {
			return err
		}
		if err := tx.SetRunState(ctx, runID, model.RunTimedOut, "worker timeout"); err != nil {
			return err
		}
		var err error
		id, err = tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, RunID: runID,
			Kind: model.QuestionStuck, AllowText: true, Question: "ship the cache now? (asked again)", Options: RunawayOptions()})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// An answer meant for a question that a timeout replaced runs no command (see SCENARIOS WD-40, OA-53).
func TestWD40AnswerToAReplacedQuestion(t *testing.T) {
	ctx := context.Background()
	for _, raw := range []string{"1", "2", StuckCancel} {
		t.Run("WD-40_unbound_"+raw+"_is_refused", func(t *testing.T) {
			e := newEnv(t)
			id := e.askedAgain(t, model.QuestionTool)
			_, err := e.svc.Answer(ctx, taskID, raw, Ref{Revision: e.task(t, taskID).Revision})
			if !errors.Is(err, ErrStaleAnswer) {
				t.Fatalf("Answer = %v, want ErrStaleAnswer", err)
			}
			for _, want := range []string{"--question " + id, "--text TEXT", StuckCancel, StuckRedirect} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not say %q", err, want)
				}
			}
			if q, err := e.st.Question(ctx, id); err != nil || !q.AnsweredAt.IsZero() || e.state(t) != model.TaskNeedsOwner {
				t.Errorf("question = %+v %v, task %s; want both waiting", q, err, e.state(t))
			}
		})
	}
	t.Run("WD-40_a_named_number_runs_its_command", func(t *testing.T) {
		e := newEnv(t)
		id := e.askedAgain(t, model.QuestionTool)
		if _, err := e.svc.Answer(ctx, taskID, "1", Ref{QuestionID: id}); err != nil || e.state(t) != model.TaskCanceled {
			t.Errorf("Answer = %v, task %s; want it canceled", err, e.state(t))
		}
	})
	t.Run("WD-40_an_unbound_text_redirects", func(t *testing.T) {
		e := newEnv(t)
		e.askedAgain(t, model.QuestionTool)
		if _, err := e.svc.AnswerText(ctx, taskID, "", "ship it", Ref{}); err != nil || e.state(t) != model.TaskQueued {
			t.Errorf("AnswerText = %v, task %s; want it queued", err, e.state(t))
		}
	})
	t.Run("WD-40_a_stuck_question_that_replaced_none_takes_a_bare_number", func(t *testing.T) {
		e := newEnv(t)
		e.parkRunaway(t)
		if _, err := e.svc.Answer(ctx, taskID, "1", Ref{}); err != nil || e.state(t) != model.TaskCanceled {
			t.Errorf("Answer = %v, task %s; want it canceled", err, e.state(t))
		}
	})
}

// An unreadable question list refuses the answer as the store's error, never as a verdict (see SCENARIOS WD-40).
func TestWD40UnreadableQuestionsRefuseTheAnswer(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, err := e.st.Question(ctx, e.askedAgain(t, model.QuestionTool))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.refuseReplaced(ctx, q); err == nil || errors.Is(err, ErrStaleAnswer) {
		t.Errorf("refuseReplaced = %v, want the store's error", err)
	}
}
