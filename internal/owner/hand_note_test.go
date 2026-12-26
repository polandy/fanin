package owner

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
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
	t.Run("OA-100_no_note_records_no_event_after_a_run_that_did_not_report_blocked", func(t *testing.T) {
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

// report stores a result of kind on the run of t1.
func (e *env) report(t *testing.T, kind model.ResultKind) {
	t.Helper()
	res := model.Result{Kind: kind, Text: "which database?"}
	if kind == model.ResultBlocked {
		res.Reason = model.ReasonNeedsDecision
	}
	e.edit(t, func(ctx context.Context, tx *store.Tx) error { return tx.SetRunResult(ctx, runID, res) })
}

func TestResumeWithoutNote(t *testing.T) {
	ctx := context.Background()
	answer := func(raw, text string, note *string) func(*testing.T, *env) {
		return func(t *testing.T, e *env) {
			t.Helper()
			if _, err := e.svc.AnswerNote(ctx, taskID, raw, text, note, Ref{QuestionID: e.stuckOf(t)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	resume := func(t *testing.T, e *env) {
		t.Helper()
		if err := e.svc.ResumeTaskNote(ctx, taskID, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	// stuckRun runs the command of a stuck answer directly.
	stuckRun := func(d Delivery) func(*testing.T, *env) {
		return func(t *testing.T, e *env) {
			t.Helper()
			d.Question = model.OwnerQuestion{ID: "q1", TaskID: taskID}
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				_, err := runStuckCommandNote(ctx, tx, d.Question, d, stuckWhy, "", false)
				return err
			})
		}
	}
	for _, tc := range []struct {
		name   string
		result model.ResultKind
		act    func(*testing.T, *env)
		want   []string
	}{
		{"OA-104_answer_resume_stores_the_sentence", model.ResultBlocked, answer("1", "", nil),
			[]string{ResumeWithoutNote}},
		{"OA-104_task_resume_without_a_note_stores_the_sentence", model.ResultBlocked, resume,
			[]string{ResumeWithoutNote}},
		{"OA-104_a_note_replaces_the_sentence", model.ResultBlocked, answer("1", "", strp(handNote)),
			[]string{handNote}},
		{"OA-104_typed_text_leaves_the_sentence_out", model.ResultBlocked,
			stuckRun(Delivery{Text: StuckResume, Typed: "use sqlite"}), nil},
		{"OA-104_blank_typed_text_is_no_note", model.ResultBlocked,
			stuckRun(Delivery{Text: StuckResume, Typed: "  "}), []string{ResumeWithoutNote}},
		{"OA-104_open_pr_stores_nothing", model.ResultBlocked,
			stuckRun(Delivery{Text: StuckShip}), nil},
		{"OA-104_fanins_own_answer_stores_nothing", model.ResultBlocked, func(t *testing.T, e *env) {
			t.Helper()
			if err := e.svc.AutoAnswer(ctx, e.stuckOf(t), BuiltinAutonomy().Limits); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"OA-104_a_run_that_did_not_report_blocked_stores_nothing", model.ResultNothing, answer("1", "", nil), nil},
		{"OA-104_a_run_without_a_report_stores_nothing", "", resume, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if tc.result != "" {
				e.report(t, tc.result)
			}
			e.to(t, "", model.TaskPaused)
			tc.act(t, e)
			if d := cmp.Diff(tc.want, e.events(t, model.EventOwnerNote)); d != "" {
				t.Errorf("owner_note events (-want +got):\n%s", d)
			}
			if got := e.state(t); got != model.TaskQueued {
				t.Errorf("task state = %s, want %s", got, model.TaskQueued)
			}
		})
	}
}

func TestNoteForBlocked(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shape model.Shape
		run   bool
		want  string
	}{
		{"OA-104_a_blocked_run", model.ShapePR, true, ResumeWithoutNote},
		{"OA-104_a_plan_task_takes_no_note", model.ShapePlan, true, ""},
		{"OA-104_a_task_without_a_run", model.ShapePR, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			const id = model.TaskID("t9")
			var got string
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: string(id), Shape: tc.shape}); err != nil {
					return err
				}
				if tc.run {
					const run = model.RunID("t9-1")
					if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1}); err != nil {
						return err
					}
					if err := tx.SetRunResult(ctx, run, model.Result{Kind: model.ResultBlocked,
						Reason: model.ReasonNeedsDecision, Text: "which database?"}); err != nil {
						return err
					}
				}
				var err error
				got, err = noteForBlocked(ctx, tx, id)
				return err
			})
			if got != tc.want {
				t.Errorf("noteForBlocked = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResumeDescription(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shape model.Shape
		want  string
	}{
		{"OA-104_a_pr_task_is_promised_its_note", model.ShapePR, DescResume},
		{"OA-104_a_plan_task_is_promised_no_note", model.ShapePlan, DescResumePlan},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			const id = model.TaskID("t9")
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: string(id), Shape: tc.shape}); err != nil {
					return err
				}
				if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
					return err
				}
				return tx.SetTaskState(ctx, id, model.TaskPaused, "")
			})
			if asked, err := e.svc.AskStuck(context.Background(), id, model.StopOther); err != nil || !asked {
				t.Fatalf("AskStuck = %v %v, want asked", asked, err)
			}
			var got []string
			for _, o := range e.openOf(t, id)[0].Options {
				if o.Label == StuckResume {
					got = append(got, o.Description)
				}
			}
			if d := cmp.Diff([]string{tc.want}, got); d != "" {
				t.Errorf("resume description (-want +got):\n%s", d)
			}
		})
	}
}

func TestResumeWithoutNoteRollsBack(t *testing.T) {
	t.Run("OA-104_a_failed_write_rolls_back", func(t *testing.T) {
		ctx := context.Background()
		path := storetest.Path(t)
		st := storetest.OpenFile(t, path, clock.NewManual(time.Unix(0, 0)), nil)
		e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil)}
		e.edit(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: string(taskID), Shape: model.ShapePR}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.CreateRun(ctx, model.Run{ID: runID, TaskID: taskID, Number: 1})
		})
		e.report(t, model.ResultBlocked)
		e.to(t, "", model.TaskPaused)
		qid := e.stuckOf(t)
		db, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
		if _, err := db.ExecContext(ctx, `CREATE TRIGGER fault_note BEFORE INSERT ON events WHEN NEW.type_id = `+
			`(SELECT id FROM event_types WHERE name = 'owner_note') `+
			`BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		before, err := st.EventsAfter(ctx, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Answer(ctx, taskID, "1", Ref{QuestionID: qid}); err == nil ||
			!strings.Contains(err.Error(), "injected fault") {
			t.Fatalf("Answer = %v, want the injected fault", err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 {
			t.Errorf("open questions = %d, want the question still open", len(qs))
		}
		if got := e.state(t); got != model.TaskPaused {
			t.Errorf("task state = %s, want it left %s", got, model.TaskPaused)
		}
		after, err := st.EventsAfter(ctx, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(after) != len(before) {
			t.Errorf("events = %d, want still %d", len(after), len(before))
		}
	})
}
