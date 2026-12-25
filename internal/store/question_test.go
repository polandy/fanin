package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

func question(task model.TaskID) model.OwnerQuestion {
	return model.OwnerQuestion{Cause: model.StopOther,
		TaskID: task, RunID: "r1", Question: "proj-a: ship the cache now or after the audit?",
		Options:     []model.Option{{Label: nowLabel, Description: "ships today"}, {Label: laterLabel}},
		Recommended: 0,
	}
}

func TestOwnerQuestions(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		id, err = tx.AskQuestion(ctx, question("t1"))
		return err
	})
	open, err := s.OpenQuestions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := question("t1")
	want.ID, want.Project, want.Kind, want.AskedAt = id, project, model.QuestionTranscript, t0
	want.TaskRevision = model.FirstRevision
	if d := cmp.Diff([]model.OwnerQuestion{want}, open); d != "" {
		t.Errorf("open questions (-want +got):\n%s", d)
	}

	clk.Advance(time.Minute)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.AnswerQuestion(ctx, id, nowLabel, model.AnsweredByOwner)
	})
	got, err := s.Question(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	want.Answer, want.AnsweredAt, want.AnsweredBy = nowLabel, t0.Add(time.Minute), model.AnsweredByOwner
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("answered question (-want +got):\n%s", d)
	}
	if open, err := s.OpenQuestions(ctx); err != nil || len(open) != 0 {
		t.Errorf("open questions after the answer = %v %v, want none", open, err)
	}
	wantTypes := []model.EventType{model.EventTaskCreated, model.EventQuestionAsked, model.EventQuestionAnswered}
	if d := cmp.Diff(wantTypes, eventTypes(t, s, "t1")); d != "" {
		t.Errorf("events (-want +got):\n%s", d)
	}
}

func TestOwnerQuestionFailures(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	answered := question("t1")
	answered.ID = "q1"
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.AskQuestion(ctx, answered); err != nil {
			return err
		}
		return tx.AnswerQuestion(ctx, "q1", laterLabel, model.AnsweredByOwner)
	})
	invalid := question("t1")
	invalid.Options = invalid.Options[:1]
	tests := []struct {
		name string
		fn   func(ctx context.Context, tx *Tx) error
		want error
	}{
		{"invalid question", func(ctx context.Context, tx *Tx) error { return second(tx.AskQuestion(ctx, invalid)) },
			model.ErrInvalidQuestion},
		{caseNoTask, func(ctx context.Context, tx *Tx) error {
			return second(tx.AskQuestion(ctx, question("nope")))
		}, ErrNotFound},
		{caseDup, func(ctx context.Context, tx *Tx) error { return second(tx.AskQuestion(ctx, answered)) }, nil},
		{"empty answer", func(ctx context.Context, tx *Tx) error {
			return tx.AnswerQuestion(ctx, "q1", " ", model.AnsweredByOwner)
		},
			ErrInvalid},
		{"answered twice", func(ctx context.Context, tx *Tx) error {
			return tx.AnswerQuestion(ctx, "q1", nowLabel, model.AnsweredByOwner)
		},
			ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.Transition(context.Background(), tt.fn)
			if err == nil {
				t.Fatal("Transition succeeded, want an error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("Transition: %v, want %v", err, tt.want)
			}
		})
	}
	ctx := context.Background()
	if _, err := s.Question(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Question(nope): %v, want ErrNotFound", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE owner_questions SET options = '{'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Question(ctx, "q1"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("Question on a corrupt row: %v, want ErrCorrupt", err)
	}
}

func TestOpenTaskQuestion(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1", "t2")
	if _, err := s.OpenTaskQuestion(ctx, "t1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("OpenTaskQuestion without a question = %v, want ErrNotFound", err)
	}
	dialog := question("t1")
	dialog.Kind = model.QuestionDialog
	var first, second string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		first, err = tx.AskQuestion(ctx, question("t1"))
		return err
	})
	clk.Advance(time.Second)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		second, err = tx.AskQuestion(ctx, dialog)
		return err
	})
	got, err := s.OpenTaskQuestion(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != second || got.Kind != model.QuestionDialog || got.AllowText {
		t.Errorf("OpenTaskQuestion = %q %s text=%v, want the newest %q dialog without text", got.ID, got.Kind,
			got.AllowText, second)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.AnswerQuestion(ctx, second, nowLabel, model.AnsweredByOwner)
	})
	if got, err := s.OpenTaskQuestion(ctx, "t1"); err != nil || got.ID != first {
		t.Errorf("OpenTaskQuestion after the answer = %q %v, want %q", got.ID, err, first)
	}
	if _, err := s.OpenTaskQuestion(ctx, "t2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("OpenTaskQuestion of another task = %v, want ErrNotFound", err)
	}
}

func TestQuestionAllowText(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	q := question("t1")
	q.AllowText = true
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		id, err = tx.AskQuestion(ctx, q)
		return err
	})
	got, err := s.Question(context.Background(), id)
	if err != nil || !got.AllowText {
		t.Errorf("Question = %+v %v, want AllowText", got, err)
	}
	bad := question("t1")
	bad.Kind, bad.AllowText = model.QuestionDialog, true
	err = s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		_, err := tx.AskQuestion(ctx, bad)
		return err
	})
	if !errors.Is(err, model.ErrInvalidQuestion) {
		t.Errorf("AskQuestion of a dialog with free text = %v, want ErrInvalidQuestion", err)
	}
}

// OA-2: the answer is logged as "owner answer for <run>: <answer>".
func TestAnswerQuestionEvent(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	noRun := question("t1")
	noRun.RunID = ""
	var withRun, taskOnly string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		if withRun, err = tx.AskQuestion(ctx, question("t1")); err != nil {
			return err
		}
		taskOnly, err = tx.AskQuestion(ctx, noRun)
		return err
	})
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.AnswerQuestion(ctx, withRun, nowLabel, model.AnsweredByOwner); err != nil {
			return err
		}
		return tx.AnswerQuestion(ctx, taskOnly, laterLabel, model.AnsweredByOwner)
	})
	evs, err := s.Events(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range evs {
		if e.Type == model.EventQuestionAnswered {
			got = append(got, e.Detail)
		}
	}
	want := []string{"owner answer for r1: now", "owner answer for t1: later"}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("answer events (-want +got):\n%s", d)
	}
}

func TestOpenRunQuestions(t *testing.T) {
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	other := question("t1")
	other.RunID = "r2"
	ids := map[string]string{}
	for _, q := range []struct {
		name string
		q    model.OwnerQuestion
	}{{"first", question("t1")}, {"other", other}, {"answered", question("t1")}, {"second", question("t1")}} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			id, err := tx.AskQuestion(ctx, q.q)
			ids[q.name] = id
			return err
		})
		clk.Advance(time.Second)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.AnswerQuestion(ctx, ids["answered"], nowLabel, model.AnsweredByOwner)
	})
	var got []string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		qs, err := tx.OpenRunQuestions(ctx, "r1")
		for _, q := range qs {
			got = append(got, q.ID)
		}
		return err
	})
	if d := cmp.Diff([]string{ids["first"], ids["second"]}, got); d != "" {
		t.Errorf("WA-3 open questions of r1, oldest first (-want +got):\n%s", d)
	}
}

func TestCloseTaskQuestions(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	stuck := model.OwnerQuestion{Cause: model.StopOther, TaskID: "t1", Kind: model.QuestionStuck, Question: "t1 waits on failed t0",
		Options: []model.Option{{Label: "release"}, {Label: "cancel"}}}
	var stuckID, transcriptID string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		if stuckID, err = tx.AskQuestion(ctx, stuck); err != nil {
			return err
		}
		transcriptID, err = tx.AskQuestion(ctx, question("t1"))
		return err
	})
	t.Run("OA-14_closes_the_open_questions_of_the_kind_only", func(t *testing.T) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CloseTaskQuestions(ctx, "t1", model.QuestionStuck, "task started")
		})
		got, err := s.Question(ctx, stuckID)
		if err != nil || got.Answer != "task started" || got.AnsweredAt.IsZero() || got.AnsweredBy != model.AnsweredByFanin {
			t.Errorf("stuck question = %+v, %v; want it answered by fanin with %q", got, err, "task started")
		}
		open, err := s.OpenQuestions(ctx)
		if err != nil || len(open) != 1 || open[0].ID != transcriptID {
			t.Errorf("open questions = %+v, %v; want the transcript question only", open, err)
		}
		evs, err := s.Events(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if last := evs[len(evs)-1]; last.Type != model.EventQuestionAnswered || last.Detail != "owner answer for t1: task started" {
			t.Errorf("last event = %+v, want question_answered with the close", last)
		}
	})
	t.Run("OA-14_nothing_open_is_no_error", func(t *testing.T) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CloseTaskQuestions(ctx, "t1", model.QuestionStuck, "task started")
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CloseTaskQuestions(ctx, "t9", model.QuestionStuck, "task started")
		})
	})
}

// TestToolQuestionsCloseWithTheirRun covers SCENARIOS AW-27: a run that ends closes its open tool questions as
// fanin's own answer; its other questions and other runs' tool questions stay open.
func TestToolQuestionsCloseWithTheirRun(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1", "t2")
	tool := question("t1")
	tool.ID, tool.Kind = "tool", model.QuestionTool
	dialog := question("t1")
	dialog.ID, dialog.Kind = "dialog", model.QuestionDialog
	other := question("t2")
	other.ID, other.RunID, other.Kind = "q-other-run", "r2", model.QuestionTool
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, r := range []model.Run{{ID: "r1", TaskID: "t1", Number: 1}, {ID: "r2", TaskID: "t2", Number: 1}} {
			if err := tx.CreateRun(ctx, r); err != nil {
				return err
			}
		}
		for _, q := range []model.OwnerQuestion{tool, dialog, other} {
			if _, err := tx.AskQuestion(ctx, q); err != nil {
				return err
			}
		}
		return tx.SetRunState(ctx, "r1", model.RunFailed, "pane gone")
	})
	got, err := s.Question(ctx, "tool")
	if want := RunEndedAnswer + "run r1 is failed"; err != nil || got.Answer != want || got.AnsweredBy != model.AnsweredByFanin {
		t.Errorf("tool question %+v %v, want closed by fanin with %q", got, err, want)
	}
	for _, id := range []string{"dialog", "q-other-run"} {
		if q, err := s.Question(ctx, id); err != nil || q.Answer != "" {
			t.Errorf("question %s = %+v %v, want still open", id, q, err)
		}
	}
}

func TestWidenedScopeSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	s, err := Open(ctx, path, clock.NewManual(t0))
	if err != nil {
		t.Fatal(err)
	}
	createTasks(t, s, "t1")
	paths := []string{"internal/scope/", "docs/dev/"}
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskAllowedPaths(ctx, "t1", paths); err != nil {
			return err
		}
		q := question("t1")
		q.Kind, q.WidenPaths = model.QuestionScope, []string{"cmd/**"}
		q.Options = []model.Option{{Label: model.ScopeWiden}, {Label: "Split"}}
		id, err = tx.AskQuestion(ctx, q)
		return err
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, path, clock.NewManual(t0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	task, err := s.Task(ctx, "t1")
	if err != nil || !cmp.Equal(task.AllowedPaths, paths) {
		t.Errorf("SC-3 allowed_paths after restart = %v %v, want %v", task.AllowedPaths, err, paths)
	}
	q, err := s.Question(ctx, id)
	if err != nil || q.Kind != model.QuestionScope || !cmp.Equal(q.WidenPaths, []string{"cmd/**"}) {
		t.Errorf("SC-3 question after restart = %+v %v, want the scope question with cmd/**", q, err)
	}
}

// TestAnswerInterventionOA52 covers SCENARIOS OA-52: only an owner answer that differs from the recommendation logs
// owner_intervened.
func TestAnswerInterventionOA52(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer string
		by     model.AnsweredBy
		want   int
	}{
		{"owner_off_recommendation", laterLabel, model.AnsweredByOwner, 1},
		{"owner_matches_recommendation", nowLabel, model.AnsweredByOwner, 0},
		{"fanin_off_recommendation", laterLabel, model.AnsweredByFanin, 0},
		{"pane_off_recommendation", laterLabel, model.AnsweredByPane, 0},
	} {
		t.Run("OA-52_"+tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				id, err := tx.AskQuestion(ctx, question("t1"))
				if err != nil {
					return err
				}
				return tx.AnswerQuestion(ctx, id, tc.answer, tc.by)
			})
			evs, err := s.EventsAfter(context.Background(), 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, ev := range evs {
				if ev.Type == model.EventOwnerIntervened {
					kinds = append(kinds, ev.Attrs[model.AttrKind])
				}
			}
			if len(kinds) != tc.want || (tc.want == 1 && kinds[0] != model.InterventionAnswerOffRecommendation) {
				t.Errorf("owner_intervened kinds = %v, want %d of %q", kinds, tc.want, model.InterventionAnswerOffRecommendation)
			}
		})
	}
}

// laterLabel and nowLabel are the option labels in the question tests.
const (
	laterLabel = "later"
	nowLabel   = "now"
)

// TestInvalidEventAttrsDoNotBlockAnswers: an events row whose attrs are not JSON (empty, legacy text) must not
// abort the json_extract lookups behind answering a question and behind the stats arbiter read.
func TestInvalidEventAttrsDoNotBlockAnswers(t *testing.T) {
	for _, bad := range []string{"", "not json", "{broken"} {
		t.Run("attrs_"+bad, func(t *testing.T) {
			s, _ := newStore(t)
			ctx := context.Background()
			createTasks(t, s, "t1")
			for _, typ := range []model.EventType{model.EventQuestionAsked, model.EventQuestionAnswered, model.EventOwnerIntervened, model.EventReviewResult} {
				rawEvent(t, s, typ, project, "t1", toDB(t0), "", "", bad)
			}
			q := question("t1")
			q.Arbiter = true
			var id string
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				var err error
				id, err = tx.AskQuestion(ctx, q)
				return err
			})
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				return tx.AnswerQuestion(ctx, id, nowLabel, model.AnsweredByOwner)
			})
			var agreed string
			if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(json_extract(attrs, '$.arbiter_agreed'), '') FROM events_v
				WHERE type = ? AND json_valid(attrs) AND json_extract(attrs, '$.arbiter_agreed') IS NOT NULL`,
				string(model.EventQuestionAnswered)).Scan(&agreed); err != nil {
				t.Fatal(err)
			}
			if agreed != "true" {
				t.Errorf("arbiter_agreed = %q, want \"true\": the arbiter flag was not read", agreed)
			}
			got, err := s.StatsData(ctx, t0.Add(-time.Hour), t0.Add(time.Hour))
			if err != nil {
				t.Fatalf("StatsData with invalid attrs: %v", err)
			}
			if len(got.Arbiter) == 0 {
				t.Errorf("arbiter rows empty, want the arbiter question and its answer")
			}
		})
	}
}

func TestStoreOpenTaskQuestions(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1", "t2")
	if got, err := s.OpenTaskQuestions(ctx, "t1"); err != nil || len(got) != 0 {
		t.Fatalf("OpenTaskQuestions without a question = %v %v, want none", got, err)
	}
	var ids []string
	for _, task := range []model.TaskID{"t1", "t1", "t2"} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			id, err := tx.AskQuestion(ctx, question(task))
			ids = append(ids, id)
			return err
		})
		clk.Advance(time.Second)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.AnswerQuestion(ctx, ids[0], "answered", model.AnsweredByOwner)
	})
	got, err := s.OpenTaskQuestions(ctx, "t1")
	if err != nil || len(got) != 1 || got[0].ID != ids[1] {
		t.Errorf("OpenTaskQuestions = %+v %v, want only %s", got, err, ids[1])
	}
}

// see SCENARIOS OA-54
func TestLastAnsweredQuestion(t *testing.T) {
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	last := func() (model.OwnerQuestion, error) {
		var q model.OwnerQuestion
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			var err error
			q, err = tx.LastAnsweredQuestion(ctx, "t1")
			return err
		})
		return q, err
	}
	if _, err := last(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LastAnsweredQuestion without an answer = %v, want ErrNotFound", err)
	}
	var ids []string
	for range 2 {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			id, err := tx.AskQuestion(ctx, question("t1"))
			ids = append(ids, id)
			return err
		})
	}
	for _, id := range []string{ids[1], ids[0]} {
		clk.Advance(time.Second)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.AnswerQuestion(ctx, id, nowLabel, model.AnsweredByOwner)
		})
	}
	if got, err := last(); err != nil || got.ID != ids[0] || got.Answer != nowLabel {
		t.Errorf("LastAnsweredQuestion = %q %q %v, want the one answered last, %q", got.ID, got.Answer, err, ids[0])
	}
}

// see SCENARIOS SC-30
func TestSetQuestionText(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		id, err = tx.AskQuestion(ctx, question("t1"))
		return err
	})
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetQuestionText(ctx, id, "new text") })
	q, err := s.Question(t.Context(), id)
	if err != nil || q.Question != "new text" {
		t.Fatalf("question = %+v, %v; want the new text", q, err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.AnswerQuestion(ctx, id, nowLabel, model.AnsweredByOwner)
	})
	err = s.Transition(t.Context(), func(ctx context.Context, tx *Tx) error { return tx.SetQuestionText(ctx, id, "late") })
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("answered question: err = %v, want ErrNotFound", err)
	}
	err = s.Transition(t.Context(), func(ctx context.Context, tx *Tx) error { return tx.SetQuestionText(ctx, "nope", "x") })
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown question: err = %v, want ErrNotFound", err)
	}
}

// see SCENARIOS SC-46
func TestAnswerCarriesTheRefusedRule(t *testing.T) {
	const rule = "the newest rule"
	refuse := func(id, rule string) func(context.Context, *Tx) error {
		return func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoRefused, Project: project, TaskID: "t1",
				Attrs: model.Attrs{model.AttrRule: rule, model.AttrQuestion: id}})
			return err
		}
	}
	for name, tc := range map[string]struct {
		seed func(t *testing.T, s *Store)
		want string
	}{
		"SC-46_the_newest_refusal_of_the_question_wins": {func(t *testing.T, s *Store) {
			mustTx(t, s, refuse("q1", "an older rule"))
			mustTx(t, s, refuse("q1", rule))
			mustTx(t, s, refuse("q2", "another question's rule"))
		}, rule},
		"SC-46_a_question_never_refused_has_no_rule": {func(t *testing.T, s *Store) {
			mustTx(t, s, refuse("q2", "another question's rule"))
		}, ""},
		"SC-46_a_refusal_with_broken_attrs_does_not_block_the_answer": {func(t *testing.T, s *Store) {
			rawEvent(t, s, model.EventAutoRefused, project, "t1", toDB(t0), "", "", "{broken")
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			q := question("t1")
			q.ID, q.Kind, q.WidenPaths = "q1", model.QuestionScope, []string{"docs/a.md"}
			q.AllowText, q.Recommended = false, 0
			q.Options = []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				_, err := tx.AskQuestion(ctx, q)
				return err
			})
			tc.seed(t, s)
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				return tx.AnswerQuestion(ctx, "q1", model.ScopeLeave, model.AnsweredByOwner)
			})
			ev, err := s.LastTaskEvent(t.Context(), "t1", model.EventQuestionAnswered)
			if err != nil || ev.Attrs[model.AttrRule] != tc.want {
				t.Errorf("question_answered attrs = %v, %v; want rule %q", ev.Attrs, err, tc.want)
			}
		})
	}
}
