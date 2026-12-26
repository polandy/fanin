package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

const blockDetail = "blocked t1-1: gate error #42: forge down"

// reportPR records that r1 reported done_pr #42.
func (e *env) reportPR(t *testing.T) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, runID, model.RunWorking, ""); err != nil {
			return err
		}
		if err := tx.SetRunResult(ctx, runID, model.Result{Kind: model.ResultDonePR, PR: 42}); err != nil {
			return err
		}
		return tx.SetRunState(ctx, runID, model.RunReported, "")
	}); err != nil {
		t.Fatal(err)
	}
}

// waitOwner moves t1 to needs_owner and asks its stuck question in the same transaction; it returns its ID.
func (e *env) waitOwner(t *testing.T) string {
	t.Helper()
	asked, err := e.svc.AskStuckWith(context.Background(), taskID, model.StopOther, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskStateCause(ctx, taskID, model.TaskNeedsOwner, stopCause(e.retryable), blockDetail)
	})
	if err != nil || !asked {
		t.Fatalf("AskStuckWith = %v %v, want asked", asked, err)
	}
	qs := e.openOf(t, taskID)
	if len(qs) != 1 {
		t.Fatalf("open questions = %v, want one", qs)
	}
	return qs[0].ID
}

func TestAskStuckNeedsOwner(t *testing.T) {
	for _, tc := range []struct {
		name string
		pr   bool
		want []string
	}{
		{"OA-16_a_blocked_worker_offers_resume_mark_done_and_cancel", false,
			[]string{StuckResume, StuckMarkDone, StuckCancel}},
		{"OA-16_a_reported_PR_offers_retry_gate_first", true,
			[]string{StuckRetryGate, StuckResume, StuckMarkDone, StuckCancel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			fn := &fakeNotifier{}
			e.svc.SetNotifier(notify.Questions{N: fn})
			if tc.pr {
				e.reportPR(t)
			}
			e.waitOwner(t)
			q := e.openOf(t, taskID)[0]
			if d := cmp.Diff(tc.want, labelsOf(q)); d != "" {
				t.Errorf("options (-want +got):\n%s", d)
			}
			if q.Kind != model.QuestionStuck || q.Recommended != 0 || q.RunID != "" {
				t.Errorf("question = %+v, want stuck, no run, the first option recommended", q)
			}
			if want := "t1 is needs_owner: " + blockDetail; q.Question != want {
				t.Errorf("question = %q, want %q", q.Question, want)
			}
			if len(fn.got) != 1 {
				t.Errorf("notes = %+v, want one", fn.got)
			}
		})
	}
	t.Run("OA-16_a_failed_before_stores_no_question_and_no_state", func(t *testing.T) {
		e := newEnv(t)
		boom := errors.New("boom")
		_, err := e.svc.AskStuckWith(context.Background(), taskID, model.StopOther, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskStateCause(ctx, taskID, model.TaskNeedsOwner, stopCause(e.retryable), blockDetail); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("AskStuckWith = %v, want boom", err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task = %s, want it left %s", got, model.TaskRunning)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %v, want none", qs)
		}
	})
	t.Run("OA-16_a_task_with_an_open_dialog_gets_no_second_question", func(t *testing.T) {
		e := newEnv(t)
		e.ask(t, model.QuestionDialog, false)
		asked, err := e.svc.AskStuckWith(context.Background(), taskID, model.StopOther, nil)
		if err != nil || asked {
			t.Errorf("AskStuckWith = %v %v, want not asked", asked, err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 {
			t.Errorf("open questions = %v, want only the dialog", qs)
		}
	})
}

func TestAnswerNeedsOwner(t *testing.T) {
	t.Run("OA-17_retry_gate_runs_the_task_and_logs_gate_retried", func(t *testing.T) {
		e := newEnv(t)
		e.reportPR(t)
		qid := e.waitOwner(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{QuestionID: qid}); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
		want := []string{RetryGateDetail + ": " + StuckAnswerReason + qid}
		if d := cmp.Diff(want, e.events(t, model.EventGateRetried)); d != "" {
			t.Errorf("gate_retried events (-want +got):\n%s", d)
		}
		ev := e.lastEvent(t, model.EventGateRetried)
		if ev.RunID != runID {
			t.Errorf("gate_retried run = %q, want %q", ev.RunID, runID)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %v, want none", qs)
		}
		if run, err := e.st.Run(context.Background(), runID); err != nil || run.State != model.RunReported {
			t.Errorf("run = %v %v, want it left %s", run.State, err, model.RunReported)
		}
	})
	t.Run("OA-17_mark_done_ends_the_task_and_its_run", func(t *testing.T) {
		e := newEnv(t)
		qid := e.waitOwner(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "2", Ref{QuestionID: qid}); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskDone {
			t.Errorf("task = %s, want %s", got, model.TaskDone)
		}
		if run, err := e.st.Run(context.Background(), runID); err != nil || run.State != model.RunCanceled {
			t.Errorf("run = %v %v, want %s", run.State, err, model.RunCanceled)
		}
		ev := e.lastEvent(t, model.EventTaskMarkedDone)
		if want := MarkDoneDetail + ": " + StuckAnswerReason + qid; ev.Detail != want || ev.RunID != runID {
			t.Errorf("task_marked_done = %q run %q, want %q run %q", ev.Detail, ev.RunID, want, runID)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %v, want none", qs)
		}
	})
	t.Run("OA-17_retry_gate_without_a_reported_PR_is_refused_and_the_question_stays", func(t *testing.T) {
		e := newEnv(t)
		e.reportPR(t)
		qid := e.waitOwner(t)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, runID, model.RunWorking, "")
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{QuestionID: qid}); !errors.Is(err, ErrNotWaiting) {
			t.Errorf("Answer = %v, want ErrNotWaiting", err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 {
			t.Errorf("open questions = %v, want the question kept", qs)
		}
		if got := e.state(t); got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want it left %s", got, model.TaskNeedsOwner)
		}
	})
	t.Run("OA-17_a_task_PR_without_a_run_report_gets_a_retry_gate_the_answer_accepts", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskPR(ctx, taskID, 42)
		}); err != nil {
			t.Fatal(err)
		}
		qid := e.waitOwner(t)
		q, err := e.st.Question(context.Background(), qid)
		if err != nil {
			t.Fatal(err)
		}
		if len(q.Options) == 0 || q.Options[0].Label != StuckRetryGate {
			t.Fatalf("options = %v, want %q first", q.Options, StuckRetryGate)
		}
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{QuestionID: qid}); err != nil {
			t.Fatalf("Answer = %v, want the offered retry gate accepted", err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
	})
	t.Run("OA-18_mark_done_on_a_task_that_moved_on_resolves_the_question_with_a_note", func(t *testing.T) {
		e := newEnv(t)
		qid := e.waitOwner(t)
		e.to(t, "", model.TaskRunning)
		d, err := e.svc.Answer(context.Background(), taskID, "2", Ref{QuestionID: qid})
		if err != nil {
			t.Fatalf("Answer = %v, want the question resolved", err)
		}
		if want := StaleAnswer + "t1 is running"; d.Note != want {
			t.Errorf("note = %q, want %q", d.Note, want)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %v, want none", qs)
		}
		if q, err := e.st.Question(context.Background(), qid); err != nil || q.AnsweredBy != model.AnsweredByFanin {
			t.Errorf("answered by %q %v, want %q", q.AnsweredBy, err, model.AnsweredByFanin)
		}
	})
}

func TestCloseStale(t *testing.T) {
	t.Run("OA-18_a_task_that_left_needs_owner_closes_its_stuck_question", func(t *testing.T) {
		e := newEnv(t)
		e.waitOwner(t)
		e.to(t, "", model.TaskDone)
		closed, err := e.svc.CloseStale(context.Background(), taskID)
		if err != nil || !closed {
			t.Fatalf("CloseStale = %v %v, want closed", closed, err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %v, want none", qs)
		}
		want := "owner answer for t1: " + StaleAnswer + "t1 is done"
		if got := e.lastEvent(t, model.EventQuestionAnswered).Detail; got != want {
			t.Errorf("question_answered = %q, want %q", got, want)
		}
	})
	t.Run("OA-18_a_dependent_whose_wait_was_resumed_closes_its_question", func(t *testing.T) {
		e := newEnv(t)
		e.askStuck(t)
		if err := e.svc.ResumeTask(context.Background(), taskID, ""); err != nil {
			t.Fatal(err)
		}
		if closed, err := e.svc.CloseStale(context.Background(), nextID); err != nil || !closed {
			t.Fatalf("CloseStale = %v %v, want closed", closed, err)
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none", qs)
		}
	})
	t.Run("OA-18_a_task_still_stuck_keeps_its_question", func(t *testing.T) {
		e := newEnv(t)
		e.waitOwner(t)
		if closed, err := e.svc.CloseStale(context.Background(), taskID); err != nil || closed {
			t.Errorf("CloseStale = %v %v, want not closed", closed, err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 {
			t.Errorf("open questions = %v, want one", qs)
		}
	})
	t.Run("OA-18_other_kinds_are_left_alone", func(t *testing.T) {
		e := newEnv(t)
		e.ask(t, model.QuestionTranscript, true)
		e.to(t, "", model.TaskRunning)
		if closed, err := e.svc.CloseStale(context.Background(), taskID); err != nil || closed {
			t.Errorf("CloseStale = %v %v, want not closed", closed, err)
		}
	})
	t.Run("OA-18_a_done_task_closes_every_open_question", func(t *testing.T) {
		e := newEnv(t)
		e.ask(t, model.QuestionTranscript, true)
		e.ask(t, model.QuestionDialog, false)
		e.to(t, "", model.TaskDone)
		if closed, err := e.svc.CloseStale(context.Background(), taskID); err != nil || !closed {
			t.Fatalf("CloseStale = %v %v, want closed", closed, err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %v, want none", qs)
		}
	})
	t.Run("OA-18_a_done_task_without_a_question_closes_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "", model.TaskDone)
		if closed, err := e.svc.CloseStale(context.Background(), taskID); err != nil || closed {
			t.Errorf("CloseStale = %v %v, want not closed", closed, err)
		}
	})
	t.Run("OA-18_an_unknown_task", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.CloseStale(context.Background(), "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("CloseStale = %v, want ErrNotFound", err)
		}
	})
}

// lastEvent is the newest event of typ of t1.
func (e *env) lastEvent(t *testing.T, typ model.EventType) model.Event {
	t.Helper()
	var ev model.Event
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		ev, err = tx.LastTaskEvent(ctx, taskID, typ)
		return err
	}); err != nil {
		t.Fatalf("last %s: %v", typ, err)
	}
	return ev
}

func TestStuckNeverRecommendsMarkDoneForAnOpenPR(t *testing.T) {
	t.Run("OA-16_a_series_clash_block_with_an_unmerged_PR_recommends_retry_gate_not_mark_done", func(t *testing.T) {
		e := newEnv(t)
		e.reportPR(t)
		e.waitOwner(t)
		q := e.openOf(t, taskID)[0]
		got := q.Options[q.Recommended].Label
		if got != StuckRetryGate {
			t.Errorf("recommended = %q, want %q for an open unmerged PR", got, StuckRetryGate)
		}
	})
}
