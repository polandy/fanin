package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// stuckOf asks the stuck question of t1 in its current state and returns its ID.
func (e *env) stuckOf(t *testing.T) string {
	t.Helper()
	if asked, err := e.svc.AskStuck(context.Background(), taskID, model.StopOther); err != nil || !asked {
		t.Fatalf("AskStuck = %v %v, want asked", asked, err)
	}
	qs := e.openOf(t, taskID)
	if len(qs) != 1 {
		t.Fatalf("open questions = %v, want one", qs)
	}
	return qs[0].ID
}

// pause moves t1 to paused, through running when it is queued.
func (e *env) pause(t *testing.T) {
	t.Helper()
	if e.state(t) == model.TaskQueued {
		e.to(t, "", model.TaskRunning, model.TaskPaused)
		return
	}
	e.to(t, "", model.TaskPaused)
}

// edit changes t1 in one transaction, e.g. to add a label before its question is asked.
func (e *env) edit(t *testing.T, fn func(ctx context.Context, tx *store.Tx) error) {
	t.Helper()
	if err := e.st.Transition(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func TestAutoAnswerRoutine(t *testing.T) {
	t.Run("OA-23_a_paused_task_is_resumed_by_the_recommended_option_and_recorded", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "token budget spent", model.TaskPaused)
		qid := e.stuckOf(t)
		if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task = %s, want %s", got, model.TaskQueued)
		}
		q, err := e.st.Question(context.Background(), qid)
		if err != nil || q.Answer != StuckResume || q.AnsweredBy != model.AnsweredByFanin {
			t.Errorf("question = %q by %q (%v), want %q by %q", q.Answer, q.AnsweredBy, err, StuckResume,
				model.AnsweredByFanin)
		}
		want := []string{"auto-answered t1: resume"}
		if d := cmp.Diff(want, e.events(t, model.EventAutoAnswered)); d != "" {
			t.Errorf("auto_answered events (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]string{ResumeDetail + ": " + AutoAnswerReason + qid}, e.events(t, model.EventTaskResumed)); d != "" {
			t.Errorf("task_resumed events (-want +got):\n%s", d)
		}
	})
	t.Run("OA-23_a_needs_owner_task_without_a_pr_is_resumed", func(t *testing.T) {
		e := newEnv(t)
		qid := e.waitOwner(t)
		if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task = %s, want %s", got, model.TaskQueued)
		}
		if d := cmp.Diff([]string{"auto-answered t1: resume"}, e.events(t, model.EventAutoAnswered)); d != "" {
			t.Errorf("auto_answered events (-want +got):\n%s", d)
		}
	})
	t.Run("OA-24_a_reported_pr_gets_retry_gate", func(t *testing.T) {
		e := newEnv(t)
		e.reportPR(t)
		qid := e.waitOwner(t)
		if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
		if d := cmp.Diff([]string{"auto-answered t1: retry gate"}, e.events(t, model.EventAutoAnswered)); d != "" {
			t.Errorf("auto_answered events (-want +got):\n%s", d)
		}
		if got := e.events(t, model.EventGateRetried); len(got) != 1 {
			t.Errorf("gate_retried events = %v, want one", got)
		}
	})
	t.Run("OA-23_a_high_priority_task_is_answered_like_any_other", func(t *testing.T) {
		e := newEnv(t)
		e.edit(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskPriority(ctx, taskID, model.PriorityHigh)
		})
		e.to(t, "", model.TaskPaused)
		if err := e.svc.AutoAnswer(context.Background(), e.stuckOf(t), BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task = %s, want %s", got, model.TaskQueued)
		}
	})
	t.Run("OA-23_a_question_closed_meanwhile_is_left_alone", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "", model.TaskPaused)
		qid := e.stuckOf(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{QuestionID: qid}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); !errors.Is(err, ErrAutoRefused) {
			t.Errorf("AutoAnswer = %v, want ErrAutoRefused", err)
		}
		if got := e.events(t, model.EventAutoAnswered); len(got) != 0 {
			t.Errorf("auto_answered events = %v, want none", got)
		}
	})
}

// see SCENARIOS AU-33
func TestAutoAnswerFailedTask(t *testing.T) {
	t.Run("AU-33_a_failed_task_with_a_transient_cause_is_resumed_and_recorded", func(t *testing.T) {
		e := newEnv(t)
		e.edit(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskStateCause(ctx, taskID, model.TaskFailed, model.StopTransient, failDetail)
		})
		if err := e.svc.AutoAnswer(context.Background(), e.stuckOf(t), BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task = %s, want %s", got, model.TaskQueued)
		}
		if d := cmp.Diff([]string{"auto-answered t1: resume"}, e.events(t, model.EventAutoAnswered)); d != "" {
			t.Errorf("auto_answered events (-want +got):\n%s", d)
		}
	})
}

func TestAutoAnswerRefused(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *env) string
	}{
		{"OA-25_a_failed_task_stays_with_the_owner", func(t *testing.T, e *env) string {
			e.retryable = false
			e.to(t, failDetail, model.TaskFailed)
			return e.stuckOf(t)
		}},
		{"OA-25_a_wait_on_a_failed_task_is_never_released_automatically", func(t *testing.T, e *env) string {
			e.dependent(t)
			e.to(t, "", model.TaskFailed)
			if asked, err := e.svc.AskStuck(context.Background(), nextID, model.StopOther); err != nil || !asked {
				t.Fatalf("AskStuck = %v %v, want asked", asked, err)
			}
			return e.openOf(t, nextID)[0].ID
		}},
		{"OA-25_a_release_labelled_task_stays_with_the_owner", func(t *testing.T, e *env) string {
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: nextID, Project: proj, Title: "bump", Shape: model.ShapePR,
					Labels: []string{"release"}}); err != nil {
					return err
				}
				if err := tx.SetTaskState(ctx, nextID, model.TaskRunning, ""); err != nil {
					return err
				}
				return tx.SetTaskStateCause(ctx, nextID, model.TaskPaused, stopCause(e.retryable), "")
			})
			if asked, err := e.svc.AskStuck(context.Background(), nextID, model.StopOther); err != nil || !asked {
				t.Fatalf("AskStuck = %v %v, want asked", asked, err)
			}
			return e.openOf(t, nextID)[0].ID
		}},
		{"PH-22_a_dirty_worktree_question_stays_with_the_owner", func(t *testing.T, e *env) string {
			e.to(t, DirtyTreeDetail("/srv/x", []string{"a.go"}, false), model.TaskPaused)
			return e.stuckOf(t)
		}},
		{"OA-25_a_transcript_question_stays_with_the_owner", func(t *testing.T, e *env) string {
			return e.ask(t, model.QuestionTranscript, true)
		}},
		{"OA-25_a_dialog_stays_with_the_owner", func(t *testing.T, e *env) string {
			return e.ask(t, model.QuestionDialog, false)
		}},
		{"OA-25_a_tool_question_stays_with_the_owner", func(t *testing.T, e *env) string {
			return e.ask(t, model.QuestionTool, true)
		}},
		{"OA-25_a_plan_question_stays_with_the_owner", func(t *testing.T, e *env) string {
			return e.ask(t, model.QuestionPlan, false)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			qid := tc.setup(t, e)
			err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits)
			if !errors.Is(err, ErrAutoRefused) {
				t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
			}
			q, qerr := e.st.Question(context.Background(), qid)
			if qerr != nil || !q.AnsweredAt.IsZero() {
				t.Errorf("question = %+v (%v), want it still open", q, qerr)
			}
			if got := e.events(t, model.EventAutoAnswered); len(got) != 0 {
				t.Errorf("auto_answered events = %v, want none", got)
			}
		})
	}
	t.Run("OA-25_a_resume_that_led_to_the_same_stop_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "", model.TaskPaused)
		if err := e.svc.AutoAnswer(context.Background(), e.stuckOf(t), BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		e.pause(t)
		err := e.svc.AutoAnswer(context.Background(), e.stuckOf(t), BuiltinAutonomy().Limits)
		if !errors.Is(err, ErrAutoRefused) {
			t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
		}
		if got := e.events(t, model.EventAutoAnswered); len(got) != 1 {
			t.Errorf("auto_answered events = %v, want one", got)
		}
	})
}

func TestAutoAnswerNeedsRetryable(t *testing.T) {
	t.Run("OA-25_a_question_no_retry_helps_recommends_cancel_and_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.retryable = false
		e.to(t, "run budget spent", model.TaskPaused)
		qid := e.stuckOf(t)
		q, err := e.st.Question(context.Background(), qid)
		if err != nil {
			t.Fatal(err)
		}
		if (q.Cause == model.StopTransient) || q.Options[q.Recommended].Label != StuckCancel {
			t.Errorf("question retryable %v recommends %q, want false and %q", (q.Cause == model.StopTransient),
				q.Options[q.Recommended].Label, StuckCancel)
		}
		if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); !errors.Is(err, ErrAutoRefused) {
			t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
		}
		if got := e.state(t); got != model.TaskPaused {
			t.Errorf("task = %s, want it still %s", got, model.TaskPaused)
		}
	})
}

// see SCENARIOS AU-3
func TestAU3AutoAnswerNamesTheLatestRun(t *testing.T) {
	e := newEnv(t)
	e.to(t, "", model.TaskPaused)
	if err := e.svc.AutoAnswer(context.Background(), e.stuckOf(t), BuiltinAutonomy().Limits); err != nil {
		t.Fatal(err)
	}
	evs, err := e.st.TaskEventsOfType(context.Background(), taskID, model.EventAutoAnswered)
	if err != nil || len(evs) != 1 || evs[0].RunID != runID {
		t.Errorf("auto_answered = %+v (%v), want one of run %s", evs, err, runID)
	}
}
