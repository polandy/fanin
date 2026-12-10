package owner

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	proj    = "alpha"
	taskID  = model.TaskID("t1")
	runID   = model.RunID("r1")
	optShip = "ship"
	optWait = "wait"
	gitPush = "Allow git push?"
	unknown = "nope"
)

var errSend = errors.New("send failed")

// fakeDeliverer records every delivery and fails with err when set.
type fakeDeliverer struct {
	got    []Delivery
	err    error
	during func() // another writer, run while the answer is delivered
}

func (f *fakeDeliverer) Deliver(_ context.Context, d Delivery) error {
	if f.err != nil {
		return f.err
	}
	if f.during != nil {
		f.during()
	}
	f.got = append(f.got, d)
	return nil
}

type env struct {
	st  *store.Store
	del *fakeDeliverer
	svc *Service
	// retryable marks the task_state moves of the helpers as retryable; a test of a cause no retry helps clears it.
	retryable bool
}

// parallelTests holds the tests that already run in parallel; a test may build several envs.
var parallelTests sync.Map

// newEnv opens a real store with task t1 running in run r1.
func newEnv(t *testing.T) *env {
	t.Helper()
	if _, again := parallelTests.LoadOrStore(t, true); !again {
		t.Parallel()
	}
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"),
		clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: runID, TaskID: taskID, Number: 1})
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	del := &fakeDeliverer{}
	return &env{st: st, del: del, svc: New(st, del, nil), retryable: true}
}

func (e *env) ask(t *testing.T, kind model.QuestionKind, text bool) string {
	t.Helper()
	id, err := e.svc.Ask(context.Background(), model.OwnerQuestion{TaskID: taskID, RunID: runID, Kind: kind,
		AllowText: text, Question: "alpha: ship the cache now?",
		Options: []model.Option{{Label: optShip}, {Label: optWait}}})
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	return id
}

func (e *env) state(t *testing.T) model.TaskState {
	t.Helper()
	var s model.TaskState
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, taskID)
		s = task.State
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

func (e *env) events(t *testing.T, typ model.EventType) []string {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev.Detail)
		}
	}
	return out
}

func TestAnswer(t *testing.T) {
	t.Run("OA-1_dialog_takes_only_an_option_number", func(t *testing.T) {
		for _, raw := range []string{"ship it", "0", "3", "12", ""} {
			e := newEnv(t)
			id := e.ask(t, model.QuestionDialog, false)
			_, err := e.svc.Answer(context.Background(), taskID, raw, Ref{})
			if !errors.Is(err, ErrInvalidAnswer) {
				t.Fatalf("Answer(%q) = %v, want ErrInvalidAnswer", raw, err)
			}
			if want := "1) ship, 2) wait"; !strings.Contains(err.Error(), want) {
				t.Errorf("Answer(%q) error %q does not list the options %q", raw, err, want)
			}
			q, qerr := e.st.Question(context.Background(), id)
			if qerr != nil || q.Answer != "" || len(e.del.got) != 0 || len(e.events(t, model.EventQuestionAnswered)) != 0 {
				t.Errorf("Answer(%q): answer %q, sent %v; want nothing sent or recorded", raw, q.Answer, e.del.got)
			}
		}
	})
	t.Run("OA-1_option_number_is_pressed_as_a_key", func(t *testing.T) {
		e := newEnv(t)
		e.ask(t, model.QuestionDialog, false)
		if _, err := e.svc.Answer(context.Background(), taskID, " 2 ", Ref{}); err != nil {
			t.Fatal(err)
		}
		if len(e.del.got) != 1 || e.del.got[0].Mode != DeliverKey || e.del.got[0].Option != 2 || e.del.got[0].Text != optWait {
			t.Errorf("deliveries %+v, want key 2 (%s)", e.del.got, optWait)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task state %s after the answer, want %s", got, model.TaskRunning)
		}
	})
	t.Run("OA-2_transcript_answer_goes_in_as_a_prompt_and_is_logged", func(t *testing.T) {
		e := newEnv(t)
		id := e.ask(t, model.QuestionTranscript, true)
		d, err := e.svc.Answer(context.Background(), taskID, "ship after the audit", Ref{})
		if err != nil {
			t.Fatal(err)
		}
		want := Delivery{Mode: DeliverPrompt, Text: "ship after the audit"}
		if diff := cmp.Diff(want, d, cmpIgnoreQuestion); diff != "" || d.Question.ID != id {
			t.Errorf("delivery (-want +got):\n%s", diff)
		}
		if len(e.del.got) != 1 {
			t.Errorf("deliveries %d, want 1", len(e.del.got))
		}
		logged := []string{"owner answer for r1: ship after the audit"}
		if diff := cmp.Diff(logged, e.events(t, model.EventQuestionAnswered)); diff != "" {
			t.Errorf("answer events (-want +got):\n%s", diff)
		}
	})
	t.Run("OA-3_failed_delivery_records_nothing", func(t *testing.T) {
		e := newEnv(t)
		id := e.ask(t, model.QuestionTranscript, false)
		e.del.err = errSend
		_, err := e.svc.Answer(context.Background(), taskID, "1", Ref{})
		if !errors.Is(err, ErrDelivery) || !errors.Is(err, errSend) {
			t.Fatalf("Answer = %v, want ErrDelivery wrapping the send error", err)
		}
		q, qerr := e.st.Question(context.Background(), id)
		if qerr != nil || q.Answer != "" || len(e.events(t, model.EventQuestionAnswered)) != 0 {
			t.Errorf("after a failed send: answer %q err %v; want nothing recorded", q.Answer, qerr)
		}
		if got := e.state(t); got != model.TaskNeedsOwner {
			t.Errorf("task state %s, want still %s", got, model.TaskNeedsOwner)
		}
	})
	t.Run("OA-3_no_deliverer_fails_closed", func(t *testing.T) {
		e := newEnv(t)
		e.ask(t, model.QuestionTranscript, false)
		svc := New(e.st, NoDeliverer{}, nil)
		if _, err := svc.Answer(context.Background(), taskID, "1", Ref{}); !errors.Is(err, ErrNoDeliverer) {
			t.Errorf("Answer = %v, want ErrNoDeliverer", err)
		}
	})
	t.Run("no_open_question", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Answer = %v, want ErrNotFound", err)
		}
	})
	t.Run("answer_without_a_run_requeues", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.Ask(context.Background(), model.OwnerQuestion{TaskID: taskID, Kind: model.QuestionTranscript,
			Question: "q?", Options: []model.Option{{Label: optShip}, {Label: optWait}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task state %s, want %s", got, model.TaskQueued)
		}
	})
}

func TestAskDialog(t *testing.T) {
	t.Run("AW-9_a_dialog_becomes_a_question_row", func(t *testing.T) {
		e := newEnv(t)
		id, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: taskID, RunID: runID,
			Text: gitPush, Options: yesNo()})
		if err != nil {
			t.Fatal(err)
		}
		open, err := e.st.OpenQuestions(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(open) != 1 || open[0].ID != id || open[0].Kind != model.QuestionDialog || open[0].AllowText ||
			open[0].Question != gitPush || open[0].Project != proj {
			t.Errorf("open questions %+v, want one dialog row for %s", open, proj)
		}
		if got := e.state(t); got != model.TaskNeedsOwner {
			t.Errorf("task state %s, want %s", got, model.TaskNeedsOwner)
		}
	})
	t.Run("AW-9_a_dialog_with_other_takes_free_text", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: taskID, RunID: runID,
			Text: gitPush, Options: yesNo(), AllowText: true})
		if err != nil {
			t.Fatal(err)
		}
		open, err := e.st.OpenQuestions(context.Background())
		if err != nil || len(open) != 1 || !open[0].AllowText {
			t.Errorf("open questions %+v %v, want one dialog row with AllowText", open, err)
		}
	})
	t.Run("AW-9_unreadable_dialog_says_so", func(t *testing.T) {
		e := newEnv(t)
		id, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: taskID, RunID: runID, Text: " ",
			Options: []string{"1", "2"}})
		if err != nil {
			t.Fatal(err)
		}
		q, err := e.st.Question(context.Background(), id)
		if err != nil || q.Question != unreadableDialog {
			t.Errorf("question %q %v, want %q", q.Question, err, unreadableDialog)
		}
	})
	t.Run("invalid_dialog_writes_nothing", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: taskID, RunID: runID, Text: "x?"})
		if !errors.Is(err, model.ErrInvalidQuestion) {
			t.Fatalf("AskDialog without options = %v, want ErrInvalidQuestion", err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task state %s, want still %s", got, model.TaskRunning)
		}
	})
	t.Run("second_question_keeps_needs_owner", func(t *testing.T) {
		e := newEnv(t)
		e.ask(t, model.QuestionTranscript, false)
		e.ask(t, model.QuestionDialog, false)
		if got := e.state(t); got != model.TaskNeedsOwner {
			t.Errorf("task state %s, want %s", got, model.TaskNeedsOwner)
		}
	})
	t.Run("AW-9_the_same_dialog_again_asks_once", func(t *testing.T) {
		e := newEnv(t)
		fn := &fakeNotifier{}
		e.svc.SetNotifier(fn)
		d := Dialog{TaskID: taskID, RunID: runID, Text: "Allow git push? 1. Yes / 2. No", Options: yesNo()}
		first, err := e.svc.AskDialog(context.Background(), d)
		if err != nil {
			t.Fatal(err)
		}
		again, err := e.svc.AskDialog(context.Background(), d)
		if err != nil {
			t.Fatal(err)
		}
		open, err := e.st.OpenQuestions(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if again != first || len(open) != 1 || len(fn.got) != 1 {
			t.Errorf("second ask = %q (first %q), open %d, notes %d; want the first question, one open, one note",
				again, first, len(open), len(fn.got))
		}
	})
	t.Run("AW-9_a_changed_dialog_supersedes_the_open_one", func(t *testing.T) {
		e := newEnv(t)
		old, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: taskID, RunID: runID, Text: "Allow push?",
			Options: yesNo()})
		if err != nil {
			t.Fatal(err)
		}
		cur, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: taskID, RunID: runID, Text: "Allow rm?",
			Options: yesNo()})
		if err != nil {
			t.Fatal(err)
		}
		q, err := e.st.Question(context.Background(), old)
		if err != nil || q.Answer != SupersededAnswer || q.AnsweredBy != model.AnsweredByFanin {
			t.Errorf("old question answer %q by %q %v, want %q by %q", q.Answer, q.AnsweredBy, err, SupersededAnswer,
				model.AnsweredByFanin)
		}
		if open, err := e.st.OpenTaskQuestion(context.Background(), taskID); err != nil || open.ID != cur {
			t.Errorf("open question %q %v, want %q", open.ID, err, cur)
		}
	})
	t.Run("AW-9_OA-1_a_dialog_takes_up_to_nine_options", func(t *testing.T) {
		e := newEnv(t)
		opts := []string{"a", "b", "c", "d", "e"}
		if _, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: taskID, RunID: runID, Text: "Pick?",
			Options: opts}); err != nil {
			t.Fatalf("AskDialog with %d options: %v", len(opts), err)
		}
		d, err := e.svc.Answer(context.Background(), taskID, "5", Ref{})
		if err != nil || d.Mode != DeliverKey || d.Option != 5 {
			t.Errorf("Answer 5 = %+v %v, want key 5", d, err)
		}
	})
	t.Run("unknown_task", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: unknown, Text: "x?", Options: []string{"a", "b"}})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("AskDialog = %v, want ErrNotFound", err)
		}
	})
}

func TestAnsweredInPane(t *testing.T) {
	t.Run("WA-3_an_answer_in_the_pane_closes_the_open_question", func(t *testing.T) {
		e := newEnv(t)
		id := e.ask(t, model.QuestionDialog, false)
		n, err := e.svc.AnsweredInPane(context.Background(), runID)
		if err != nil || n != 1 {
			t.Fatalf("AnsweredInPane = %d %v, want 1 question closed", n, err)
		}
		q, err := e.st.Question(context.Background(), id)
		if err != nil || q.Answer != AnsweredInPaneAnswer || q.AnsweredBy != model.AnsweredByPane {
			t.Errorf("answer %q by %q %v, want %q by %q", q.Answer, q.AnsweredBy, err, AnsweredInPaneAnswer,
				model.AnsweredByPane)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task state %s, want %s", got, model.TaskRunning)
		}
		logged := []string{"owner answer for r1: " + AnsweredInPaneAnswer}
		if diff := cmp.Diff(logged, e.events(t, model.EventQuestionAnswered)); diff != "" {
			t.Errorf("answer events (-want +got):\n%s", diff)
		}
		if len(e.del.got) != 0 {
			t.Errorf("deliveries %v, want none", e.del.got)
		}
	})
	t.Run("SC-17_a_blocked_run_keeps_its_scope_question_open", func(t *testing.T) {
		e := newEnv(t)
		id, err := e.svc.Ask(context.Background(), model.OwnerQuestion{TaskID: taskID, RunID: runID,
			Kind: model.QuestionScope, Question: "alpha: may I touch the docs?", WidenPaths: []string{docsDir},
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, runID, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "x"})
		}); err != nil {
			t.Fatal(err)
		}
		n, err := e.svc.AnsweredInPane(context.Background(), runID)
		if err != nil || n != 0 {
			t.Fatalf("AnsweredInPane = %d %v, want 0", n, err)
		}
		if q, err := e.st.Question(context.Background(), id); err != nil || q.Answer != "" {
			t.Errorf("answer %q %v, want the question open", q.Answer, err)
		}
	})
	t.Run("WA-3_no_open_question_changes_nothing", func(t *testing.T) {
		e := newEnv(t)
		n, err := e.svc.AnsweredInPane(context.Background(), runID)
		if err != nil || n != 0 {
			t.Fatalf("AnsweredInPane = %d %v, want 0", n, err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task state %s, want still %s", got, model.TaskRunning)
		}
	})
}

var cmpIgnoreQuestion = cmp.FilterPath(func(p cmp.Path) bool { return p.String() == "Question" }, cmp.Ignore())

// yesNo is the option labels of a push approval dialog.
func yesNo() []string { return []string{"Yes", "No"} }

func (e *env) open(t *testing.T) model.OwnerQuestion {
	t.Helper()
	q, err := e.st.OpenTaskQuestion(context.Background(), taskID)
	if err != nil {
		t.Fatalf("OpenTaskQuestion: %v", err)
	}
	return q
}

func TestOA9StaleAnswerIsRejected(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		// stale changes the task after the owner read q and returns the binding the owner answers with.
		stale func(t *testing.T, e *env, q model.OwnerQuestion) Ref
		want  string
	}{
		{"answered_in_the_pane", func(t *testing.T, e *env, q model.OwnerQuestion) Ref {
			if _, err := e.svc.AnsweredInPane(ctx, runID); err != nil {
				t.Fatal(err)
			}
			return Ref{QuestionID: q.ID, Revision: q.TaskRevision}
		}, AnsweredInPaneAnswer},
		{"superseded_by_a_newer_dialog", func(t *testing.T, e *env, q model.OwnerQuestion) Ref {
			if _, err := e.svc.AskDialog(ctx, Dialog{TaskID: taskID, RunID: runID, Text: "Allow rm?",
				Options: yesNo()}); err != nil {
				t.Fatal(err)
			}
			return Ref{QuestionID: q.ID, Revision: q.TaskRevision}
		}, SupersededAnswer},
		{"task_moved_on_since_the_question", func(t *testing.T, e *env, q model.OwnerQuestion) Ref {
			if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
					return err
				}
				return tx.SetTaskState(ctx, taskID, model.TaskNeedsOwner, "")
			}); err != nil {
				t.Fatal(err)
			}
			return Ref{QuestionID: q.ID, Revision: q.TaskRevision}
		}, "revision"},
		{"revision_never_seen", func(_ *testing.T, _ *env, q model.OwnerQuestion) Ref {
			return Ref{QuestionID: q.ID, Revision: q.TaskRevision + 7}
		}, "revision"},
		{"unknown_question", func(_ *testing.T, _ *env, q model.OwnerQuestion) Ref {
			return Ref{QuestionID: unknown, Revision: q.TaskRevision}
		}, unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			if _, err := e.svc.AskDialog(ctx, Dialog{TaskID: taskID, RunID: runID, Text: gitPush,
				Options: yesNo()}); err != nil {
				t.Fatal(err)
			}
			ref := tt.stale(t, e, e.open(t))
			answered := len(e.events(t, model.EventQuestionAnswered))
			_, err := e.svc.Answer(ctx, taskID, "1", ref)
			if !errors.Is(err, ErrStaleAnswer) {
				t.Fatalf("Answer(%+v) = %v, want ErrStaleAnswer", ref, err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Answer error %q does not say %q", err, tt.want)
			}
			if len(e.del.got) != 0 || len(e.events(t, model.EventQuestionAnswered)) != answered {
				t.Errorf("stale answer sent %v or recorded an answer; want nothing", e.del.got)
			}
		})
	}
}

func TestOA9BoundAnswerIsDelivered(t *testing.T) {
	e := newEnv(t)
	e.ask(t, model.QuestionDialog, false)
	q := e.open(t)
	if _, err := e.svc.Answer(context.Background(), taskID, "1",
		Ref{QuestionID: q.ID, Revision: q.TaskRevision}); err != nil {
		t.Fatalf("Answer bound to the open question: %v", err)
	}
	if len(e.del.got) != 1 || e.del.got[0].Question.ID != q.ID {
		t.Errorf("deliveries %+v, want one for question %s", e.del.got, q.ID)
	}
}

// A writer that moves the task on during delivery wins; only the question closes (see SCENARIOS OA-10).
func TestOA10AnswerLosesToAWriterDuringDelivery(t *testing.T) {
	e := newEnv(t)
	e.ask(t, model.QuestionDialog, false)
	first := e.open(t)
	var second string
	e.del.during = func() {
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, taskID, model.TaskRunning, "another writer")
		}); err != nil {
			t.Fatalf("another writer: %v", err)
		}
		second = e.ask(t, model.QuestionDialog, false)
	}
	if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{}); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got := e.state(t); got != model.TaskNeedsOwner {
		t.Errorf("task state = %s, want needs_owner (the newer question's)", got)
	}
	if got := e.open(t); got.ID != second {
		t.Errorf("open question = %s, want the newer %s", got.ID, second)
	}
	q, err := e.st.Question(context.Background(), first.ID)
	if err != nil || q.AnsweredAt.IsZero() {
		t.Errorf("delivered question %s = %+v %v, want it answered", first.ID, q, err)
	}
}

func TestAskWith(t *testing.T) {
	planQ := model.OwnerQuestion{TaskID: taskID, Kind: model.QuestionPlan, AllowText: true, Question: "approve?",
		Options: []model.Option{{Label: optShip}, {Label: optWait}}}

	t.Run("PL-3_a_failing_before_asks_nothing", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.AskWith(context.Background(), planQ, func(context.Context, *store.Tx) error {
			return errSend
		}); !errors.Is(err, errSend) {
			t.Fatalf("AskWith err = %v, want %v", err, errSend)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("state = %s, want running", got)
		}
		if open, err := e.st.OpenQuestions(context.Background()); err != nil || len(open) != 0 {
			t.Errorf("open questions = %v %v, want none", open, err)
		}
	})

	t.Run("PL-3_before_writes_in_the_question's_transition", func(t *testing.T) {
		e := newEnv(t)
		id, err := e.svc.AskWith(context.Background(), planQ, func(ctx context.Context, tx *store.Tx) error {
			return tx.AddPlan(ctx, store.Plan{TaskID: taskID, Revision: 1, JSON: "{}", QuestionID: "q1"})
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskNeedsOwner {
			t.Errorf("state = %s, want needs_owner", got)
		}
		if p, err := e.st.LatestPlan(context.Background(), taskID); err != nil || p.Revision != 1 || id == "" {
			t.Errorf("plan = %+v %v, question %q; want revision 1 and a question", p, err, id)
		}
	})
}
