package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const handNote = "the screenshots hint is the root cause"

func strp(s string) *string { return &s }

func TestResumeTaskNote(t *testing.T) {
	t.Run("OA-100_a_resume_note_is_stored_as_an_owner_note_event", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "", model.TaskFailed)
		if err := e.svc.ResumeTaskNote(context.Background(), taskID, stuckWhy, strp("  "+handNote+" ")); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{handNote}, e.events(t, model.EventOwnerNote)); d != "" {
			t.Errorf("owner_note events (-want +got):\n%s", d)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task state = %s, want %s", got, model.TaskQueued)
		}
	})
	t.Run("OA-100_an_empty_note_is_refused_and_nothing_is_resumed", func(t *testing.T) {
		for _, note := range []string{"", "  \n"} {
			e := newEnv(t)
			e.to(t, "", model.TaskFailed)
			err := e.svc.ResumeTaskNote(context.Background(), taskID, "", strp(note))
			if !errors.Is(err, ErrEmptyNote) {
				t.Fatalf("ResumeTaskNote(%q) = %v, want ErrEmptyNote", note, err)
			}
			if got := e.state(t); got != model.TaskFailed {
				t.Errorf("task state = %s, want it left %s", got, model.TaskFailed)
			}
			if got := e.events(t, model.EventOwnerNote); len(got) != 0 {
				t.Errorf("owner_note events = %q, want none", got)
			}
		}
	})
	t.Run("OA-100_no_note_records_no_event", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "", model.TaskFailed)
		if err := e.svc.ResumeTaskNote(context.Background(), taskID, "", nil); err != nil {
			t.Fatal(err)
		}
		if got := e.events(t, model.EventOwnerNote); len(got) != 0 {
			t.Errorf("owner_note events = %q, want none", got)
		}
	})
	t.Run("OA-102_a_task_that_cannot_resume_refuses_the_note", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "", model.TaskDone)
		err := e.svc.ResumeTaskNote(context.Background(), taskID, "", strp(handNote))
		if !errors.Is(err, ErrNotResumable) {
			t.Fatalf("ResumeTaskNote = %v, want ErrNotResumable", err)
		}
		if got := e.events(t, model.EventOwnerNote); len(got) != 0 {
			t.Errorf("owner_note events = %q, want none", got)
		}
	})
}

func TestAnswerNote(t *testing.T) {
	t.Run("OA-101_a_stuck_answer_that_resumes_stores_the_note_whatever_allow_text_says", func(t *testing.T) {
		e := newEnv(t)
		q1, _ := e.askStuck(t)
		if _, err := e.svc.AnswerNote(context.Background(), taskID, "1", "", strp(handNote), Ref{QuestionID: q1}); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{handNote}, e.events(t, model.EventOwnerNote)); d != "" {
			t.Errorf("owner_note events (-want +got):\n%s", d)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task state = %s, want %s", got, model.TaskQueued)
		}
	})
	t.Run("OA-101_an_empty_note_is_refused_before_the_answer", func(t *testing.T) {
		e := newEnv(t)
		q1, _ := e.askStuck(t)
		_, err := e.svc.AnswerNote(context.Background(), taskID, "1", "", strp(" "), Ref{QuestionID: q1})
		if !errors.Is(err, ErrEmptyNote) {
			t.Fatalf("AnswerNote = %v, want ErrEmptyNote", err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 {
			t.Errorf("open questions = %d, want the question still open", len(qs))
		}
	})
	t.Run("OA-102_an_answer_with_no_next_run_refuses_the_note_and_records_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.askStuck(t)
		_, err := e.svc.AnswerNote(context.Background(), taskID, "2", "", strp(handNote), Ref{})
		if !errors.Is(err, ErrNoNextRun) {
			t.Fatalf("AnswerNote = %v, want ErrNoNextRun", err)
		}
		if got := e.events(t, model.EventOwnerNote); len(got) != 0 {
			t.Errorf("owner_note events = %q, want none", got)
		}
		if got := e.state(t); got != model.TaskFailed {
			t.Errorf("task state = %s, want it left %s", got, model.TaskFailed)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 {
			t.Errorf("open questions = %d, want the question still open", len(qs))
		}
	})
	t.Run("OA-102_a_question_of_a_live_run_refuses_the_note", func(t *testing.T) {
		e := newEnv(t)
		e.ask(t, model.QuestionDialog, false)
		_, err := e.svc.AnswerNote(context.Background(), taskID, "1", "", strp(handNote), Ref{})
		if !errors.Is(err, ErrNoNextRun) {
			t.Fatalf("AnswerNote = %v, want ErrNoNextRun", err)
		}
		if got := e.events(t, model.EventOwnerNote); len(got) != 0 {
			t.Errorf("owner_note events = %q, want none", got)
		}
	})
}

func TestNoteRefusals(t *testing.T) {
	t.Run("OA-102_a_stale_stuck_question_refuses_the_note_and_records_nothing", func(t *testing.T) {
		e := newEnv(t)
		q1, _ := e.askStuck(t)
		e.to(t, "", model.TaskQueued)
		_, err := e.svc.AnswerNote(context.Background(), taskID, "1", "", strp(handNote), Ref{QuestionID: q1})
		if !errors.Is(err, ErrNoNextRun) {
			t.Fatalf("AnswerNote = %v, want ErrNoNextRun", err)
		}
		if got := e.events(t, model.EventOwnerNote); len(got) != 0 {
			t.Errorf("owner_note events = %q, want none", got)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 {
			t.Errorf("open questions = %d, want the question still open", len(qs))
		}
	})
	t.Run("OA-102_a_plan_task_refuses_the_note_since_its_planner_takes_none", func(t *testing.T) {
		e := newEnv(t)
		const plan = model.TaskID("pl1")
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: plan, Project: proj, Title: "plan", Shape: model.ShapePlan}); err != nil {
				return err
			}
			return appendNote(ctx, tx, plan, handNote)
		}); !errors.Is(err, ErrNoNextRun) {
			t.Fatalf("appendNote on a plan task = %v, want ErrNoNextRun", err)
		}
		if got := e.events(t, model.EventOwnerNote); len(got) != 0 {
			t.Errorf("owner_note events = %q, want none", got)
		}
	})
	t.Run("OA-102_a_stale_revision_refuses_the_note_and_records_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.askStuck(t)
		q := e.openOf(t, taskID)[0]
		err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return e.svc.recordAnswer(ctx, tx, q, Delivery{Text: "1"}, 0, handNote)
		})
		if !errors.Is(err, ErrNoNextRun) {
			t.Fatalf("recordAnswer = %v, want ErrNoNextRun", err)
		}
		if got := e.events(t, model.EventOwnerNote); len(got) != 0 {
			t.Errorf("owner_note events = %q, want none", got)
		}
	})
}
