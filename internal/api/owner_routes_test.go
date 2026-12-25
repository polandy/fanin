package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

var errSend = errors.New("pane gone")

type recordingDeliverer struct {
	got []owner.Delivery
	err error
}

func (d *recordingDeliverer) Deliver(_ context.Context, del owner.Delivery) error {
	if d.err != nil {
		return d.err
	}
	d.got = append(d.got, del)
	return nil
}

type ownerEnv struct {
	st  *store.Store
	del *recordingDeliverer
	svc *owner.Service
	url string
	c   *client.Client
}

// newOwnerEnv serves the API with the owner channel over a real store; task t1 of alpha runs in r1.
func newOwnerEnv(t *testing.T) *ownerEnv {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	del := &recordingDeliverer{}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	svc := owner.New(st, del, nil)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Owner: svc, ConfirmToken: confirmToken})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	e := &ownerEnv{st: st, del: del, svc: svc, url: srv.URL, c: client.New(srv.URL, ownerToken, nil)}
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1})
	})
	return e
}

// approveGo asks for the go on task and approves it with the confirm token.
func (e *ownerEnv) approveGo(t *testing.T, task string) {
	t.Helper()
	c, err := e.c.RequestGo(context.Background(), task)
	if err != nil {
		t.Fatalf("RequestGo: %v", err)
	}
	if _, err := client.New(e.url, confirmToken, nil).Approve(context.Background(), c.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}
}

// approveCancel asks for the cancel of task and approves it with the confirm token.
func (e *ownerEnv) approveCancel(t *testing.T, task, replacement, reason string, cascade bool) wire.Ack {
	t.Helper()
	c, err := e.c.RequestCancel(context.Background(), task, replacement, reason, cascade)
	if err != nil {
		t.Fatalf("RequestCancel: %v", err)
	}
	ack, err := client.New(e.url, confirmToken, nil).Approve(context.Background(), c.ID)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	return ack
}

func (e *ownerEnv) tx(t *testing.T, fn func(ctx context.Context, tx *store.Tx) error) {
	t.Helper()
	if err := e.st.Transition(context.Background(), fn); err != nil {
		t.Fatalf("Transition: %v", err)
	}
}

func (e *ownerEnv) ask(t *testing.T, kind model.QuestionKind, text bool) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q1", TaskID: "t1", RunID: "r1", Kind: kind,
			AllowText: text, Question: "alpha: ship now?", Options: []model.Option{{Label: "ship"}, {Label: "wait"}}})
		return err
	})
}

// question reads the open question as the owner sees it in GET /api/v1/questions.
func (e *ownerEnv) question(t *testing.T) wire.Question {
	t.Helper()
	qs, err := e.c.Questions(context.Background())
	if err != nil || len(qs.Questions) != 1 {
		t.Fatalf("Questions = %+v %v, want one", qs, err)
	}
	return qs.Questions[0]
}

func (e *ownerEnv) events(t *testing.T, typ model.EventType) []model.Event {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func wantAPIError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var ae *client.Error
	if !errors.As(err, &ae) || ae.Status != status || ae.Code != code {
		t.Fatalf("error = %v, want %d %s", err, status, code)
	}
}

// typedTable is the text the OA-21 tests type into a dialog.
const typedTable = "a table"
const titleFix = "fix"

func TestAnswerRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-1_free_text_on_a_dialog_is_refused_with_the_options", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionDialog, false)
		_, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "ship it"})
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		if !strings.Contains(err.Error(), "1) ship, 2) wait") {
			t.Errorf("error %q does not list the options", err)
		}
		if len(e.del.got) != 0 || len(e.events(t, model.EventQuestionAnswered)) != 0 {
			t.Errorf("sent %v; want nothing sent or recorded", e.del.got)
		}
	})
	t.Run("OA-1_option_number", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionDialog, false)
		ack, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "2"})
		if err != nil || ack.Detail != "option 2: wait" {
			t.Fatalf("Answer = %+v %v, want option 2: wait", ack, err)
		}
		if len(e.del.got) != 1 || e.del.got[0].Mode != owner.DeliverKey {
			t.Errorf("deliveries %+v, want one key press", e.del.got)
		}
	})
	t.Run("OA-21_text_on_a_free_text_dialog_option_is_typed", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q1", TaskID: "t1", RunID: "r1",
				Kind: model.QuestionDialog, Question: "alpha: layout?",
				Options: []model.Option{{Label: "Cards"}, {Label: "Type something.", FreeText: true}}})
			return err
		})
		ack, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Text: typedTable})
		if err != nil || ack.Detail != "option 2: Type something.: a table" {
			t.Fatalf("Answer = %+v %v, want option 2 with the text", ack, err)
		}
		if len(e.del.got) != 1 || e.del.got[0].Typed != typedTable {
			t.Errorf("deliveries %+v, want the text typed", e.del.got)
		}
	})
	t.Run("OA-21_text_without_a_free_text_option_is_refused", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionDialog, false)
		_, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Text: typedTable})
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		if !strings.Contains(err.Error(), "no free-text option") || len(e.del.got) != 0 {
			t.Errorf("error %q, sent %v; want a clear refusal and nothing sent", err, e.del.got)
		}
	})
	t.Run("OA-2_transcript_answer_is_a_prompt_and_an_event", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionTranscript, true)
		if _, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "ship after the audit"}); err != nil {
			t.Fatal(err)
		}
		if len(e.del.got) != 1 || e.del.got[0].Mode != owner.DeliverPrompt {
			t.Errorf("deliveries %+v, want one prompt", e.del.got)
		}
		evs := e.events(t, model.EventQuestionAnswered)
		if len(evs) != 1 || evs[0].Detail != "owner answer for r1: ship after the audit" {
			t.Errorf("answer events %+v, want the owner answer for r1", evs)
		}
	})
	t.Run("OA-3_failed_delivery_is_an_error_and_records_nothing", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionTranscript, false)
		e.del.err = errSend
		_, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "1"})
		wantAPIError(t, err, http.StatusBadGateway, wire.CodeDeliveryFailed)
		if len(e.events(t, model.EventQuestionAnswered)) != 0 {
			t.Error("a failed delivery recorded an answer")
		}
	})
	t.Run("no_open_question", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "1"})
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("bad_body", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionDialog, false)
		err := e.c.Post(ctx, "/api/v1/tasks/t1/answer", []int{1}, nil)
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("too_large_body", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionTranscript, true)
		_, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: strings.Repeat("x", MaxBodyBytes)})
		wantAPIError(t, err, http.StatusRequestEntityTooLarge, wire.CodeTooLarge)
	})
	t.Run("OA-9_answer_bound_to_the_open_question", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionDialog, false)
		q := e.question(t)
		if _, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "1", QuestionID: q.ID,
			Revision: q.TaskRevision}); err != nil {
			t.Fatal(err)
		}
		if len(e.del.got) != 1 {
			t.Errorf("deliveries %+v, want one", e.del.got)
		}
	})
	t.Run("OA-9_answer_to_a_question_answered_in_the_pane_is_stale", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionDialog, false)
		q := e.question(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.AnswerQuestion(ctx, q.ID, owner.AnsweredInPaneAnswer, model.AnsweredByPane)
		})
		_, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "1", QuestionID: q.ID, Revision: q.TaskRevision})
		wantAPIError(t, err, http.StatusConflict, wire.CodeStale)
		if !strings.Contains(err.Error(), owner.AnsweredInPaneAnswer) {
			t.Errorf("error %q does not say the question was %s", err, owner.AnsweredInPaneAnswer)
		}
		if len(e.del.got) != 0 {
			t.Errorf("a stale answer was sent: %v", e.del.got)
		}
	})
	t.Run("OA-9_answer_at_a_stale_revision_is_refused", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionDialog, false)
		q := e.question(t)
		_, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "1", QuestionID: q.ID,
			Revision: q.TaskRevision - 1})
		wantAPIError(t, err, http.StatusConflict, wire.CodeStale)
		if len(e.del.got) != 0 || len(e.events(t, model.EventQuestionAnswered)) != 0 {
			t.Errorf("sent %v; want nothing sent or recorded", e.del.got)
		}
	})
	t.Run("OA-31_OA-53_two_open_questions_need_a_question_id", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			for _, q := range []model.OwnerQuestion{
				{ID: "perm", Kind: model.QuestionPermission}, {ID: "dlg", Kind: model.QuestionDialog}} {
				q.TaskID, q.RunID, q.Question, q.Cause = "t1", "r1", "alpha: ship now?", model.StopOther
				q.Options = []model.Option{{Label: "merge now"}, {Label: "hold off"}}
				if _, err := tx.AskQuestion(ctx, q); err != nil {
					return err
				}
			}
			return nil
		})
		qs, err := e.c.Questions(ctx)
		if err != nil || len(qs.Questions) != 2 {
			t.Fatalf("Questions = %+v %v, want both open", qs, err)
		}
		_, err = e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "1"})
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
		if !strings.Contains(err.Error(), "--question") || !strings.Contains(err.Error(), "perm") ||
			!strings.Contains(err.Error(), "dlg") || len(e.del.got) != 0 {
			t.Errorf("error %q, deliveries %v; want both questions and --question named, nothing sent", err, e.del.got)
		}
		if _, err := e.c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "1", QuestionID: "perm"}); err != nil {
			t.Fatalf("answer to the named older question: %v", err)
		}
		if qs, err := e.c.Questions(ctx); err != nil || len(qs.Questions) != 1 || qs.Questions[0].ID != "dlg" {
			t.Errorf("after the permission answer Questions = %+v %v, want only dlg open", qs, err)
		}
	})
	t.Run("needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.ask(t, model.QuestionDialog, false)
		c := client.New(e.url, "", nil)
		_, err := c.Answer(ctx, "t1", wire.AnswerRequest{Answer: "1"})
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
	})
}

func TestGoRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-6_go_on_a_ready_task_appends_owner_go", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "t1", model.TaskGating, ""); err != nil {
				return err
			}
			return readyVerdict(ctx, tx, headSeen, "")
		})
		e.approveGo(t, "t1")
		if evs := e.events(t, model.EventOwnerGo); len(evs) != 1 || evs[0].TaskID != "t1" {
			t.Errorf("owner_go events %+v, want one for t1", evs)
		}
	})
	t.Run("go_on_a_running_task_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.RequestGo(ctx, "t1")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("go_on_an_unknown_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.RequestGo(ctx, "nope")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
}

func TestCancelRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-8_cancel_ends_the_task_with_its_reason_and_drops_it_from_the_open_tasks", func(t *testing.T) {
		e := newOwnerEnv(t)
		ack := e.approveCancel(t, "t1", "", "merged outside fanind", false)
		if ack.Status != wire.StatusOK || ack.Detail != detailApproved {
			t.Errorf("ack = %+v, want %s %q", ack, wire.StatusOK, detailApproved)
		}
		evs := e.events(t, model.EventTaskCancelled)
		if len(evs) != 1 || evs[0].TaskID != "t1" || evs[0].Detail != "merged outside fanind" {
			t.Errorf("task_cancelled events %+v, want one for t1 with the reason", evs)
		}
		ts, err := e.c.Tasks(ctx, "")
		if err != nil || len(ts.Tasks) != 0 {
			t.Errorf("open tasks = %+v %v, want none", ts.Tasks, err)
		}
	})
	t.Run("OA-22_cancel_moves_the_waits_to_the_replacement", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: waitsTitle, Shape: model.ShapePR,
				After: []model.TaskID{"t1"}}); err != nil {
				return err
			}
			return tx.CreateTask(ctx, model.Task{ID: "t3", Project: projAlpha, Title: "redo", Shape: model.ShapePR})
		})
		e.approveCancel(t, "t1", "t3", "superseded", false)
		task, err := e.st.Task(ctx, "t2")
		if err != nil || !slices.Equal(task.After, []model.TaskID{"t3"}) {
			t.Errorf("t2 after = %v %v, want [t3]", task.After, err)
		}
	})
	t.Run("OA-22_cascade_cancels_the_dependents", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: "waits on t1", Shape: model.ShapePR,
				After: []model.TaskID{"t1"}})
		})
		e.approveCancel(t, "t1", "", "obsolete", true)
		task, err := e.st.Task(ctx, "t2")
		if err != nil || task.State != model.TaskCanceled {
			t.Errorf("t2 = %v %v, want %s", task.State, err, model.TaskCanceled)
		}
	})
	t.Run("OA-22_a_replacement_that_closes_a_cycle_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: "waits on t1", Shape: model.ShapePR,
				After: []model.TaskID{"t1"}}); err != nil {
				return err
			}
			return tx.CreateTask(ctx, model.Task{ID: "t3", Project: projAlpha, Title: "redo", Shape: model.ShapePR,
				After: []model.TaskID{"t2"}})
		})
		_, err := e.c.RequestCancel(ctx, "t1", "t3", "", false)
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
		if evs := e.events(t, model.EventTaskCancelled); len(evs) != 0 {
			t.Errorf("task_cancelled events %+v, want none", evs)
		}
	})
	t.Run("OA-8_cancel_of_a_done_task_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "t1", model.TaskGating, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "t1", model.TaskDone, "")
		})
		_, err := e.c.RequestCancel(ctx, "t1", "", "", false)
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("OA-8_cancel_of_an_unknown_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.RequestCancel(ctx, "nope", "", "", false)
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("OA-8_cancel_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := client.New(e.url, "", nil).Cancel(ctx, "t1", "", "")
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
		if evs := e.events(t, model.EventTaskCancelled); len(evs) != 0 {
			t.Errorf("task_cancelled events %+v, want none", evs)
		}
	})
	t.Run("OA-8_cancel_with_a_body_that_is_no_json_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url+"/api/v1/tasks/t1/cancel",
			strings.NewReader("reason"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
		}
	})
}

func TestResumeTaskRoute(t *testing.T) {
	ctx := context.Background()
	paused := func(t *testing.T, e *ownerEnv) {
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskPaused, "paused r1: token budget spent")
		})
	}
	t.Run("OA-11_resume_queues_a_paused_task_with_the_reason", func(t *testing.T) {
		e := newOwnerEnv(t)
		paused(t, e)
		ack, err := e.c.ResumeTask(ctx, "t1", "budget raised")
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != wire.StatusOK || ack.Detail != detailTaskResumed {
			t.Errorf("ack = %+v, want %s %q", ack, wire.StatusOK, detailTaskResumed)
		}
		evs := e.events(t, model.EventTaskResumed)
		if len(evs) != 1 || evs[0].TaskID != "t1" || !strings.HasSuffix(evs[0].Detail, "budget raised") {
			t.Errorf("task_resumed events %+v, want one for t1 with the reason", evs)
		}
	})
	t.Run("OA-100_resume_stores_the_note_and_refuses_an_empty_one", func(t *testing.T) {
		e := newOwnerEnv(t)
		paused(t, e)
		empty := " "
		_, err := e.c.ResumeTaskNote(ctx, "t1", "", &empty)
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		note := "the stub is wrong"
		if _, err := e.c.ResumeTaskNote(ctx, "t1", "", &note); err != nil {
			t.Fatal(err)
		}
		evs := e.events(t, model.EventOwnerNote)
		if len(evs) != 1 || evs[0].TaskID != "t1" || evs[0].Detail != note {
			t.Errorf("owner_note events %+v, want one for t1 with the note", evs)
		}
	})
	t.Run("OA-11_resume_of_a_running_task_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunWorker(ctx, "r1", model.Worker{Agent: "a-1", Pane: "p1"}); err != nil {
				return err
			}
			return tx.SetRunState(ctx, "r1", model.RunWorking, "")
		})
		_, err := e.c.ResumeTask(ctx, "t1", "")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
		if evs := e.events(t, model.EventTaskResumed); len(evs) != 0 {
			t.Errorf("task_resumed events %+v, want none", evs)
		}
	})
	t.Run("OA-11_resume_of_an_unknown_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.ResumeTask(ctx, "nope", "")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("OA-11_resume_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		paused(t, e)
		_, err := client.New(e.url, "", nil).ResumeTask(ctx, "t1", "")
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
		if evs := e.events(t, model.EventTaskResumed); len(evs) != 0 {
			t.Errorf("task_resumed events %+v, want none", evs)
		}
	})
	t.Run("OA-11_resume_with_a_body_that_is_no_json_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		paused(t, e)
		if got := e.postRaw(t, "/api/v1/tasks/t1/resume", "reason"); got != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", got, http.StatusBadRequest)
		}
	})
}

func TestReleaseTaskRoute(t *testing.T) {
	ctx := context.Background()
	stranded := func(t *testing.T, e *ownerEnv) {
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: "next", Shape: model.ShapePR,
				After: []model.TaskID{"t1"}}); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "t1", model.TaskFailed, "spawn failed")
		})
	}
	t.Run("OA-12_release_drops_the_wait_on_a_failed_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		stranded(t, e)
		ack, err := e.c.ReleaseTask(ctx, "t2", "", "t1 is obsolete")
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != wire.StatusOK || ack.Detail != detailReleased {
			t.Errorf("ack = %+v, want %s %q", ack, wire.StatusOK, detailReleased)
		}
		evs := e.events(t, model.EventTaskReleased)
		if len(evs) != 1 || evs[0].TaskID != "t2" || !strings.HasSuffix(evs[0].Detail, "t1 is obsolete") {
			t.Errorf("task_released events %+v, want one for t2 with the reason", evs)
		}
	})
	t.Run("OA-12_drop_after_names_the_dead_wait", func(t *testing.T) {
		e := newOwnerEnv(t)
		stranded(t, e)
		if _, err := e.c.ReleaseTask(ctx, "t2", "t1", ""); err != nil {
			t.Fatal(err)
		}
		if evs := e.events(t, model.EventTaskReleased); len(evs) != 1 {
			t.Errorf("task_released events %+v, want one", evs)
		}
	})
	t.Run("OA-12_drop_after_of_a_live_task_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		stranded(t, e)
		_, err := e.c.ReleaseTask(ctx, "t2", "t2", "")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("OA-12_release_of_a_task_without_a_stranded_wait_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.ReleaseTask(ctx, "t1", "", "")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("OA-12_release_of_an_unknown_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.ReleaseTask(ctx, "nope", "", "")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("OA-12_release_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		stranded(t, e)
		_, err := client.New(e.url, "", nil).ReleaseTask(ctx, "t2", "", "")
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
	})
	t.Run("OA-12_release_with_a_body_that_is_no_json_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		stranded(t, e)
		if got := e.postRaw(t, "/api/v1/tasks/t2/release", "reason"); got != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", got, http.StatusBadRequest)
		}
	})
}

// postRaw posts body to path with the owner token and returns the status code.
func (e *ownerEnv) postRaw(t *testing.T, path, body string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func TestHoldLiftRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("MG-4_hold_lift_lifts_the_hold", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{ID: "h1", Project: projAlpha, Kind: model.HoldMerge, Reason: "merge broke"})
			return err
		})
		if _, err := e.c.LiftHold(ctx, "h1"); err != nil {
			t.Fatal(err)
		}
		if holds, err := e.st.AllHolds(ctx); err != nil || len(holds) != 0 {
			t.Errorf("holds = %v %v, want none", holds, err)
		}
		_, err := e.c.LiftHold(ctx, "h1")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
}

func TestCIHoldRoute(t *testing.T) {
	ctx := context.Background()
	e := newOwnerEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: fixOne, Project: projAlpha, Title: "fix CI", Shape: model.ShapePR})
	})
	t.Run("MG-8_opens_a_ci_hold_by_hand", func(t *testing.T) {
		ack, err := e.c.AddCIHold(ctx, projAlpha, fixOne, "job timeout")
		if err != nil || !strings.HasPrefix(ack.Detail, detailCIHold) {
			t.Fatalf("AddCIHold = %+v %v, want a detail starting %q", ack, err, detailCIHold)
		}
		holds, err := e.st.AllHolds(ctx)
		if err != nil || len(holds) != 1 || holds[0].Kind != model.HoldCI || holds[0].FixTask != fixOne {
			t.Errorf("holds = %+v %v, want one ci hold for fix1", holds, err)
		}
	})
	t.Run("MG-8_a_second_hold_for_the_same_task_is_a_bad_request", func(t *testing.T) {
		_, err := e.c.AddCIHold(ctx, projAlpha, fixOne, "")
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("FX-2_an_unknown_scope_is_a_bad_request", func(t *testing.T) {
		_, err := e.c.AddCIHoldScoped(ctx, projAlpha, fixOne, "", "everything", nil)
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("MG-8_unknown_task_is_not_found", func(t *testing.T) {
		_, err := e.c.AddCIHold(ctx, projAlpha, "nope", "")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("MG-8_unknown_project_is_not_found", func(t *testing.T) {
		_, err := e.c.AddCIHold(ctx, "nope", fixOne, "")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
}

// see SCENARIOS MG-31
func TestReleaseHoldRoute(t *testing.T) {
	ctx := context.Background()
	e := newOwnerEnv(t)
	t.Run("MG-31_opens_a_release_hold_on_the_PR", func(t *testing.T) {
		ack, err := e.c.AddReleaseHold(ctx, projAlpha, 7, "release v1.2.0")
		if err != nil || !strings.HasPrefix(ack.Detail, detailReleaseHold) {
			t.Fatalf("AddReleaseHold = %+v %v, want a detail starting %q", ack, err, detailReleaseHold)
		}
		holds, err := e.st.AllHolds(ctx)
		if err != nil || len(holds) != 1 || holds[0].Kind != model.HoldRelease || holds[0].PR != 7 {
			t.Errorf("holds = %+v %v, want one release hold on PR 7", holds, err)
		}
	})
	t.Run("MG-31_a_second_hold_on_the_same_PR_is_a_bad_request", func(t *testing.T) {
		_, err := e.c.AddReleaseHold(ctx, projAlpha, 7, "")
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("MG-31_no_PR_is_a_bad_request", func(t *testing.T) {
		_, err := e.c.AddReleaseHold(ctx, projAlpha, 0, "")
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("MG-31_unknown_project_is_not_found", func(t *testing.T) {
		_, err := e.c.AddReleaseHold(ctx, "nope", 8, "")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
}

func TestHoldFixRoute(t *testing.T) {
	ctx := context.Background()
	e := newOwnerEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		for _, id := range []model.TaskID{fixOne, "fix2"} {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "fix CI", Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		return nil
	})
	ack, err := e.c.AddCIHold(ctx, projAlpha, fixOne, "")
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(ack.Detail, detailCIHold)
	t.Run("MG-8_points_the_hold_at_another_task", func(t *testing.T) {
		ack, err := e.c.SetHoldFix(ctx, id, "fix2")
		if err != nil || ack.Detail != detailHoldFix+"fix2" {
			t.Fatalf("SetHoldFix = %+v %v", ack, err)
		}
		holds, err := e.st.AllHolds(ctx)
		if err != nil || len(holds) != 1 || holds[0].FixTask != "fix2" {
			t.Errorf("holds = %+v %v, want the hold on fix2", holds, err)
		}
	})
	t.Run("MG-8_unknown_hold_is_not_found", func(t *testing.T) {
		_, err := e.c.SetHoldFix(ctx, "nope", fixOne)
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("MG-8_unknown_task_is_not_found", func(t *testing.T) {
		_, err := e.c.SetHoldFix(ctx, id, "nope")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
}

func TestPauseRoutes(t *testing.T) {
	ctx := context.Background()
	// see SCENARIOS FP-2, CH-3
	t.Run("FP-2_CH-3_pause_sets_the_flag_the_next_worker_consumes", func(t *testing.T) {
		e := newOwnerEnv(t)
		ack, err := e.c.Pause(ctx, projAlpha)
		if err != nil || ack.Detail != detailPaused {
			t.Fatalf("Pause = %+v %v, want %q", ack, err, detailPaused)
		}
		if ack, err := e.c.Pause(ctx, projAlpha); err != nil || ack.Detail != detailAlreadyPaused {
			t.Errorf("second Pause = %+v %v, want %q", ack, err, detailAlreadyPaused)
		}
		var consumed bool
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			var err error
			consumed, err = tx.ConsumePause(ctx, projAlpha)
			return err
		})
		if p, err := e.st.Paused(ctx, projAlpha); !consumed || err != nil || p {
			t.Errorf("consumed=%v paused=%v %v; want the flag consumed", consumed, p, err)
		}
	})
	t.Run("FP-16_pause_for_stores_resume_at_and_the_snapshot_shows_it", func(t *testing.T) {
		e := newOwnerEnv(t)
		if _, err := e.c.PauseFor(ctx, projAlpha, 2*time.Hour); err != nil {
			t.Fatalf("PauseFor: %v", err)
		}
		snap, err := e.c.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		info := projectInfoOf(t, snap, projAlpha)
		if info.ResumeAt == nil || !info.ResumeAt.Equal(t0.Add(2*time.Hour)) || info.PausedSince == nil || !info.PausedSince.Equal(t0) {
			t.Errorf("paused_since/resume_at = %v/%v, want %v/%v", info.PausedSince, info.ResumeAt, t0, t0.Add(2*time.Hour))
		}
		if _, err := e.c.Pause(ctx, projGamma); err != nil {
			t.Fatal(err)
		}
		snap, err = e.c.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if info := projectInfoOf(t, snap, projGamma); info.ResumeAt != nil || info.PausedSince == nil {
			t.Errorf("pause without --for: paused_since/resume_at = %v/%v, want a start and no end", info.PausedSince, info.ResumeAt)
		}
		if info := projectInfoOf(t, snap, projGamma); info.PauseSource != wire.PauseSourceOwner {
			t.Errorf("pause_source = %q, want %q", info.PauseSource, wire.PauseSourceOwner)
		}
	})
	t.Run("FP-13_pause_for_refuses_a_bad_duration", func(t *testing.T) {
		e := newOwnerEnv(t)
		for _, span := range []time.Duration{0, -time.Hour} {
			err := e.c.Post(ctx, "/api/v1/projects/"+projAlpha+"/pause", wire.PauseRequest{For: span.String()}, &wire.Ack{})
			wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		}
		err := e.c.Post(ctx, "/api/v1/projects/"+projAlpha+"/pause", wire.PauseRequest{For: "soon"}, &wire.Ack{})
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		if p, err := e.st.Paused(ctx, projAlpha); err != nil || p {
			t.Errorf("paused after refused requests = %v %v, want false", p, err)
		}
	})
	t.Run("resume", func(t *testing.T) {
		e := newOwnerEnv(t)
		if _, err := e.c.Pause(ctx, projAlpha); err != nil {
			t.Fatal(err)
		}
		if ack, err := e.c.Resume(ctx, projAlpha); err != nil || ack.Detail != detailResumed {
			t.Fatalf("Resume = %+v %v", ack, err)
		}
		if p, err := e.st.Paused(ctx, projAlpha); err != nil || p {
			t.Errorf("paused after resume = %v %v, want false", p, err)
		}
	})
	t.Run("unknown_project", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.Pause(ctx, "nope")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
		_, err = e.c.Resume(ctx, "nope")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
}

func TestOwnerRoutesWithoutOwnerFailClosed(t *testing.T) {
	e := newEnv(t)
	_, err := client.New(e.srv.URL, ownerToken, nil).Go(context.Background(), "t1")
	wantAPIError(t, err, http.StatusInternalServerError, wire.CodeInternal)
}

func TestQuestionsRoute(t *testing.T) {
	e := newOwnerEnv(t)
	qs, err := e.c.Questions(context.Background())
	if err != nil || len(qs.Questions) != 0 {
		t.Fatalf("Questions = %+v %v, want an empty list", qs, err)
	}
	e.ask(t, model.QuestionDialog, false)
	qs, err = e.c.Questions(context.Background())
	if err != nil || len(qs.Questions) != 1 || qs.Questions[0].Kind != string(model.QuestionDialog) ||
		len(qs.Questions[0].Options) != 2 {
		t.Errorf("Questions = %+v %v, want the q1 dialog with 2 options", qs, err)
	}
}

func TestQuestionsRouteFailsClosed(t *testing.T) {
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: unreadableEvents{}, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	_, err = client.New(srv.URL, ownerToken, nil).Questions(context.Background())
	wantAPIError(t, err, http.StatusInternalServerError, wire.CodeInternal)
}

type unreadableEvents struct{ failingSource }

func (unreadableEvents) Changed() <-chan struct{} { return make(chan struct{}) }

func (unreadableEvents) OpenQuestions(context.Context) ([]model.OwnerQuestion, error) {
	return nil, errStore
}

func (unreadableEvents) EventsAfter(context.Context, int64, int) ([]model.Event, error) {
	return nil, errStore
}

type waitResult struct {
	ev  wire.Event
	err error
}

func startWait(ctx context.Context, c *client.Client, ownerOnly bool, after int64) <-chan waitResult {
	out := make(chan waitResult, 1)
	safego.Go(ctx, slog.Default(), func(ctx context.Context) {
		ev, err := c.Wait(ctx, ownerOnly, after)
		out <- waitResult{ev, err}
	})
	return out
}

func TestWaitRoute(t *testing.T) {
	t.Run("WA-2_wait_owner_returns_exactly_one_owner_event", func(t *testing.T) {
		e := newOwnerEnv(t)
		seq, err := e.st.LastEventSeq(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		got := startWait(context.Background(), e.c, true, seq)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: "noise", Shape: model.ShapePR})
		})
		e.ask(t, model.QuestionDialog, false)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "later"})
			return err
		})
		r := <-got
		if r.err != nil || r.ev.Type != string(model.EventQuestionAsked) || r.ev.TaskID != "t1" {
			t.Errorf("Wait = %+v %v, want the one question_asked of t1", r.ev, r.err)
		}
	})
	t.Run("OA-99_wait_owner_skips_a_worker_decision", func(t *testing.T) {
		e := newOwnerEnv(t)
		seq, err := e.st.LastEventSeq(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		got := startWait(context.Background(), e.c, true, seq)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Question: "keep the flag?",
				Options: []model.Option{{Label: "keep"}, {Label: "drop"}}, Chosen: 1, Why: "matches"})
			return err
		})
		e.ask(t, model.QuestionDialog, false)
		r := <-got
		if r.err != nil || r.ev.Type != string(model.EventQuestionAsked) {
			t.Errorf("Wait = %+v %v, want the question_asked after the worker_decided", r.ev, r.err)
		}
	})
	t.Run("WA-7_wait_owner_skips_a_question_closed_before_delivery", func(t *testing.T) {
		e := newOwnerEnv(t)
		seq, err := e.st.LastEventSeq(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		e.ask(t, model.QuestionDialog, false)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.AnswerQuestion(ctx, "q1", "later", model.AnsweredByFanin)
		})
		got := startWait(context.Background(), e.c, true, seq)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q2", TaskID: "t1", RunID: "r1",
				Kind: model.QuestionDialog, Question: "alpha: still open?",
				Options: []model.Option{{Label: "go"}, {Label: "later"}}})
			return err
		})
		r := <-got
		if r.err != nil || r.ev.Type != string(model.EventQuestionAsked) || r.ev.Detail != "alpha: still open?" {
			t.Errorf("Wait = %+v %v, want the open question q2 and not the closed q1", r.ev, r.err)
		}
	})
	t.Run("WA-7_an_open_question_is_delivered_once", func(t *testing.T) {
		e := newOwnerEnv(t)
		seq, err := e.st.LastEventSeq(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		e.ask(t, model.QuestionDialog, false)
		first := <-startWait(context.Background(), e.c, true, seq)
		if first.err != nil || first.ev.Type != string(model.EventQuestionAsked) {
			t.Fatalf("Wait = %+v %v, want the open question", first.ev, first.err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		again := startWait(ctx, e.c, true, first.ev.Seq)
		cancel()
		if r := <-again; !errors.Is(r.err, context.Canceled) {
			t.Errorf("Wait after the delivered event = %+v %v, want no second event", r.ev, r.err)
		}
	})
	t.Run("WA-2_wait_without_owner_returns_the_next_event", func(t *testing.T) {
		e := newOwnerEnv(t)
		r := <-startWait(context.Background(), e.c, false, 0)
		if r.err != nil || r.ev.Seq != 1 || r.ev.Type != string(model.EventTaskCreated) {
			t.Errorf("Wait = %+v %v, want event 1 task_created", r.ev, r.err)
		}
	})
	t.Run("WA-2_wait_ends_when_the_context_ends", func(t *testing.T) {
		e := newOwnerEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		got := startWait(ctx, e.c, true, client.FromNow)
		cancel()
		if r := <-got; !errors.Is(r.err, context.Canceled) {
			t.Errorf("Wait after cancel = %+v %v, want context.Canceled", r.ev, r.err)
		}
	})
	t.Run("bad_parameters", func(t *testing.T) {
		e := newEnv(t)
		for _, path := range []string{"/api/v1/wait?owner=maybe", "/api/v1/wait?after=-3"} {
			resp := e.do(t, http.MethodGet, path, ownerToken, nil)
			if resp.StatusCode != http.StatusBadRequest || decodeError(t, resp).Code != wire.CodeBadRequest {
				t.Errorf("GET %s = %d, want 400 bad_request", path, resp.StatusCode)
			}
		}
	})
	t.Run("unreadable_store", func(t *testing.T) {
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: unreadableEvents{}, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		_, err = client.New(srv.URL, ownerToken, nil).Wait(context.Background(), true, 0)
		wantAPIError(t, err, http.StatusInternalServerError, wire.CodeInternal)
	})
}

func TestSetPriorityRoute(t *testing.T) {
	ctx := context.Background()
	queued := func(t *testing.T, e *ownerEnv) {
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: titleFix, Shape: model.ShapePR})
		})
	}
	t.Run("OA-20_priority_high_on_a_queued_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		queued(t, e)
		ack, err := e.c.SetPriority(ctx, "t2", string(model.PriorityHigh))
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != wire.StatusOK || ack.Detail != detailPriority+string(model.PriorityHigh) {
			t.Errorf("ack = %+v, want %s %q", ack, wire.StatusOK, detailPriority+string(model.PriorityHigh))
		}
		if task, err := e.st.Task(ctx, "t2"); err != nil || task.Priority != model.PriorityHigh {
			t.Errorf("t2 priority = %q %v, want %q", task.Priority, err, model.PriorityHigh)
		}
		if evs := e.events(t, model.EventTaskPrioritized); len(evs) != 1 || evs[0].TaskID != "t2" {
			t.Errorf("task_prioritized events %+v, want one for t2", evs)
		}
	})
	t.Run("OA-20_priority_on_a_running_task_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.SetPriority(ctx, "t1", string(model.PriorityHigh))
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("OA-20_unknown_priority_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		queued(t, e)
		_, err := e.c.SetPriority(ctx, "t2", "urgent")
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("OA-20_priority_of_an_unknown_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.SetPriority(ctx, "nope", string(model.PriorityHigh))
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("OA-20_priority_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		queued(t, e)
		_, err := client.New(e.url, "", nil).SetPriority(ctx, "t2", string(model.PriorityHigh))
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
	})
	t.Run("OA-20_priority_with_a_body_that_is_no_json_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		queued(t, e)
		if got := e.postRaw(t, "/api/v1/tasks/t2/priority", "high"); got != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", got, http.StatusBadRequest)
		}
	})
}

// fixOne is the fix task ID the hold tests share.
const fixOne = "fix1"

func TestExpediteRoute(t *testing.T) {
	ctx := context.Background()
	const why = "unblocks the release"
	task := func(t *testing.T, e *ownerEnv, id model.TaskID, lane bool) {
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: titleFix, Prompt: "fix it",
				Shape: model.ShapePR, OwnerTask: lane, FixLane: lane})
		})
	}
	t.Run("OA-32_expedite_puts_a_queued_task_in_the_fix_lane", func(t *testing.T) {
		e := newOwnerEnv(t)
		task(t, e, "t2", false)
		ack, err := e.c.ExpediteTask(ctx, "t2", why, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != wire.StatusOK || ack.Detail != detailExpedited {
			t.Errorf("ack = %+v, want %s %q", ack, wire.StatusOK, detailExpedited)
		}
		if got, err := e.st.Task(ctx, "t2"); err != nil || !got.FixLane {
			t.Errorf("t2 = lane %v %v, want the fix lane", got.FixLane, err)
		}
		if evs := e.events(t, model.EventTaskExpedited); len(evs) != 1 || evs[0].TaskID != "t2" ||
			evs[0].Detail != model.ExpediteDetail+why {
			t.Errorf("task_expedited events %+v, want one for t2 with the reason", evs)
		}
	})
	t.Run("CH-39_expedite_naming_an_open_lane_tasks_file_answers_the_match_and_force_enters", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			for _, id := range []model.TaskID{"t2", "t3"} {
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: titleFix, Shape: model.ShapePR,
					Prompt: "fix pkg/x/x_test.go", OwnerTask: true}); err != nil {
					return err
				}
			}
			return nil
		})
		if _, err := e.c.ExpediteTask(ctx, "t2", why, false, false); err != nil {
			t.Fatal(err)
		}
		ack, err := e.c.ExpediteTask(ctx, "t3", why, false, false)
		if err != nil || !strings.Contains(ack.Detail, "duplicate of fix task t2") {
			t.Fatalf("ack = %+v, %v; want the match with t2", ack, err)
		}
		if got, err := e.st.Task(ctx, "t3"); err != nil || got.FixLane || got.DuplicateOf != "t2" {
			t.Errorf("t3 = lane %v duplicate_of %q %v, want a duplicate of t2", got.FixLane, got.DuplicateOf, err)
		}
		ack, err = e.c.ExpediteTask(ctx, "t3", why, true, false)
		if err != nil || ack.Detail != detailExpedited {
			t.Fatalf("forced ack = %+v, %v; want %q", ack, err, detailExpedited)
		}
		if got, err := e.st.Task(ctx, "t3"); err != nil || !got.FixLane || got.DuplicateOf != "" {
			t.Errorf("t3 = lane %v duplicate_of %q %v, want the lane", got.FixLane, got.DuplicateOf, err)
		}
	})
	t.Run("OA-95_expedite_with_now_marks_the_task_to_start_now", func(t *testing.T) {
		e := newOwnerEnv(t)
		task(t, e, "t2", false)
		ack, err := e.c.ExpediteTask(ctx, "t2", why, false, true)
		if err != nil {
			t.Fatal(err)
		}
		if ack.Detail != detailExpeditedNow {
			t.Errorf("ack = %+v, want %q", ack, detailExpeditedNow)
		}
		now, err := e.st.StartNowTasks(ctx, projAlpha)
		if got, rerr := e.st.Task(ctx, "t2"); err != nil || rerr != nil || !got.FixLane || !now["t2"] {
			t.Errorf("t2 = lane %v start now %v %v %v, want both", got.FixLane, now["t2"], err, rerr)
		}
		if evs := e.events(t, model.EventTaskExpedited); len(evs) != 1 || evs[0].Attrs[model.AttrStartNow] != model.AttrTrue {
			t.Errorf("task_expedited events %+v, want one with start_now", evs)
		}
		snap, err := e.c.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(snap.Tasks, func(w wire.Task) bool { return w.ID == "t2" }); i < 0 || !snap.Tasks[i].StartNow {
			t.Errorf("snapshot task t2 = %+v, want start_now", snap.Tasks)
		}
	})
	t.Run("OA-32_expedite_of_a_running_task_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.ExpediteTask(ctx, "t1", why, false, false)
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("CH-21_expedite_with_a_busy_lane_queues_instead_of_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		task(t, e, "t2", false)
		task(t, e, "t3", true)
		if _, err := e.c.ExpediteTask(ctx, "t2", why, false, false); err != nil {
			t.Fatalf("expedite = %v, want it queued", err)
		}
		if got, err := e.st.Task(ctx, "t2"); err != nil || !got.FixLane {
			t.Errorf("t2 = lane %v %v, want the fix lane", got.FixLane, err)
		}
	})
	t.Run("OA-32_expedite_without_a_reason_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		task(t, e, "t2", false)
		_, err := e.c.ExpediteTask(ctx, "t2", "", false, false)
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("OA-32_expedite_of_an_unknown_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.ExpediteTask(ctx, "nope", why, false, false)
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("OA-32_expedite_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		task(t, e, "t2", false)
		_, err := client.New(e.url, "", nil).ExpediteTask(ctx, "t2", why, false, false)
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
		if got, err := e.st.Task(ctx, "t2"); err != nil || got.FixLane {
			t.Errorf("t2 = lane %v %v, want it unchanged", got.FixLane, err)
		}
	})
}

// scopeDocs is the glob the scope route tests add.
const scopeDocs = "docs/"

func TestScopeRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("SC-3_widen_adds_the_globs_and_records_scope_widened", func(t *testing.T) {
		e := newOwnerEnv(t)
		ack, err := e.c.WidenScope(ctx, "t1", []string{"docs/dev/", "cmd/**"}, "schema registration")
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != wire.StatusOK {
			t.Errorf("ack = %+v, want %s", ack, wire.StatusOK)
		}
		if got, err := e.st.Task(ctx, "t1"); err != nil || !slices.Contains(got.AllowedPaths, "docs/dev/") || !slices.Contains(got.AllowedPaths, "cmd/**") {
			t.Errorf("allowed_paths = %v %v, want both globs", got.AllowedPaths, err)
		}
		if evs := e.events(t, model.EventScopeWidened); len(evs) != 1 || evs[0].TaskID != "t1" {
			t.Errorf("scope_widened events %+v, want one for t1", evs)
		}
	})
	t.Run("SC-3_an_invalid_glob_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.WidenScope(ctx, "t1", []string{"/etc/passwd"}, "")
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		if evs := e.events(t, model.EventScopeWidened); len(evs) != 0 {
			t.Errorf("scope_widened events %+v, want none", evs)
		}
	})
	t.Run("SC-3_no_globs_is_a_bad_request", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.WidenScope(ctx, "t1", nil, "")
		wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
	})
	t.Run("SC-3_widen_of_an_unknown_task", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := e.c.WidenScope(ctx, "nope", []string{scopeDocs}, "")
		wantAPIError(t, err, http.StatusNotFound, wire.CodeNotFound)
	})
	t.Run("SC-3_widen_of_a_finished_task_is_a_conflict", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "")
		})
		_, err := e.c.WidenScope(ctx, "t1", []string{scopeDocs}, "")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
	})
	t.Run("SC-3_widen_needs_the_owner_token", func(t *testing.T) {
		e := newOwnerEnv(t)
		_, err := client.New(e.url, "", nil).WidenScope(ctx, "t1", []string{scopeDocs}, "")
		wantAPIError(t, err, http.StatusUnauthorized, wire.CodeUnauthorized)
	})
}

// see SCENARIOS SC-17
func TestQuestionDTOState(t *testing.T) {
	open := model.OwnerQuestion{Cause: model.StopOther, ID: "q1"}
	if got := questionDTO(open).State; got != wire.QuestionOpen {
		t.Errorf("state of an open question = %q, want %q", got, wire.QuestionOpen)
	}
	closed := model.OwnerQuestion{Cause: model.StopOther, ID: "q2", Answer: model.ScopeWiden, AnsweredBy: model.AnsweredByFanin}
	if got := questionDTO(closed).State; got != wire.QuestionAnswered {
		t.Errorf("state of a closed question = %q, want %q", got, wire.QuestionAnswered)
	}
}

// see SCENARIOS DP-17, DP-19
func TestDeployDrainRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("DP-19_the_drain_is_stored_and_the_snapshot_shows_since_and_until", func(t *testing.T) {
		e := newOwnerEnv(t)
		if _, err := e.c.DeployDrain(ctx, 2*time.Hour); err != nil {
			t.Fatalf("DeployDrain: %v", err)
		}
		d, on, err := e.st.DeployDrain(ctx)
		if err != nil || !on || !d.Until.Equal(t0.Add(2*time.Hour)) {
			t.Fatalf("stored drain = %+v %v %v, want one until %v", d, on, err, t0.Add(2*time.Hour))
		}
		snap, err := e.c.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := snap.Drain.Deploy
		if got == nil || !got.Since.Equal(t0) || !got.Until.Equal(t0.Add(2*time.Hour)) {
			t.Errorf("snapshot drain.deploy = %+v, want %v to %v", got, t0, t0.Add(2*time.Hour))
		}
	})
	t.Run("DP-19_a_snapshot_without_a_drain_has_no_deploy_field", func(t *testing.T) {
		e := newOwnerEnv(t)
		snap, err := e.c.Snapshot(ctx)
		if err != nil || snap.Drain.Deploy != nil {
			t.Errorf("snapshot drain.deploy = %+v %v, want none", snap.Drain.Deploy, err)
		}
	})
	t.Run("DP-19_a_bad_duration_is_refused", func(t *testing.T) {
		e := newOwnerEnv(t)
		for _, span := range []string{"0s", "-1h", "soon", ""} {
			err := e.c.Post(ctx, "/api/v1/deploy/drain", wire.DeployDrainRequest{For: span}, &wire.Ack{})
			wantAPIError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		}
		if _, on, err := e.st.DeployDrain(ctx); err != nil || on {
			t.Errorf("drain after refused requests = %v %v, want off", on, err)
		}
	})
}
