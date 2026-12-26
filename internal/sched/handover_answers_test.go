package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

const (
	answerYes = "yes"
	answerNo  = "no"
)

// seedAnswer asks a question of task a1 as kind and answers it by who; a non-empty note follows in the same transaction.
func (h *harness) seedAnswer(run model.RunID, kind model.QuestionKind, question, answer, note string, by model.AnsweredBy) {
	h.t.Helper()
	h.seedQuestion(run, model.OwnerQuestion{Kind: kind, Question: question, Options: []model.Option{{Label: answerYes},
		{Label: answerNo}}}, answer, note, by)
}

// seedQuestion asks q of task a1 and answers it as seedAnswer does.
func (h *harness) seedQuestion(run model.RunID, q model.OwnerQuestion, answer, note string, by model.AnsweredBy) {
	h.t.Helper()
	h.clk.Advance(time.Second)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		q.TaskID, q.RunID, q.Project = "a1", run, projAlpha
		if q.Cause == "" {
			q.Cause = model.StopOther
		}
		id, err := tx.AskQuestion(ctx, q)
		if err != nil {
			return err
		}
		if err := tx.AnswerQuestion(ctx, id, answer, by); err != nil {
			return err
		}
		if note == "" {
			return nil
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerNote, Project: projAlpha, TaskID: "a1", Detail: note})
		return err
	})
}

// handoverOf is the handover document of run 1 of task a1.
func (h *harness) handoverOf() (string, error) {
	h.t.Helper()
	var out string
	var err error
	h.onLoop(func(ctx context.Context) {
		ho, e := h.s.handover(ctx, h.run(RunID("a1", 1)), "wall time spent")
		out, err = ho.Markdown(), e
	})
	return out, err
}

func answersHarness(t *testing.T) *harness {
	h := newHarness(t, testConfig())
	h.start()
	h.addTask(ownerTask("a1"))
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	return h
}

func TestHandoverAnswers(t *testing.T) {
	parallel(t)
	const section = "### Answers of the owner\n\n"
	t.Run("AW-72_the_answers_of_all_earlier_runs_come_oldest_first_with_their_notes", func(t *testing.T) {
		h := answersHarness(t)
		h.seedAnswer(RunID("a1", 1), model.QuestionTool, "805 lines: one PR or split?", "One PR", "", model.AnsweredByOwner)
		h.seedAnswer(RunID("a1", 2), model.QuestionDialog, "repair the branch?", "I push it", "keep the tests apart",
			model.AnsweredByPane)
		got, err := h.handoverOf()
		if err != nil {
			t.Fatal(err)
		}
		first, second := strings.Index(got, "805 lines: one PR or split? → One PR"), strings.Index(got,
			"repair the branch? → I push it (note: keep the tests apart)")
		if first < 0 || second < first || !strings.Contains(got, section) || !strings.Contains(got, "do not ask it again") {
			t.Errorf("handover lacks the two answers oldest first, the note and the settled rule:\n%s", got)
		}
	})
	t.Run("AW-72_a_fanind_question_and_an_open_one_stay_out", func(t *testing.T) {
		h := answersHarness(t)
		h.seedAnswer("", model.QuestionStuck, "stuck: resume?", "resume", "", model.AnsweredByOwner)
		h.seedAnswer("", model.QuestionParked, "parked: keep?", model.ParkedKeep, "", model.AnsweredByOwner)
		h.seedAnswer(RunID("a1", 1), model.QuestionTool, "closed by fanin", "worker ended: x", "", model.AnsweredByFanin)
		h.askAs(h.run(RunID("a1", 1)), "still open?")
		got, err := h.handoverOf()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, section+prompt.NoAnswers) {
			t.Errorf("handover = %s, want the no-answers text", got)
		}
		for _, bad := range []string{"stuck: resume?", "parked: keep?", "closed by fanin", "still open?"} {
			if strings.Contains(got, bad) {
				t.Errorf("handover holds %q:\n%s", bad, got)
			}
		}
	})
	t.Run("AW-72_a_pane_answer_and_fanind_unknown_status_question_are_not_settled_answers", func(t *testing.T) {
		h := answersHarness(t)
		run := RunID("a1", 1)
		h.seedAnswer(run, model.QuestionDialog, "closed by the report", owner.AnsweredInPaneAnswer, "", model.AnsweredByPane)
		h.seedQuestion(run, model.OwnerQuestion{Kind: model.QuestionDialog, Question: "pane only?", Options: []model.Option{
			{Label: model.PaneAnswered}, {Label: model.PaneLookAgain}}}, model.PaneAnswered, "", model.AnsweredByOwner)
		h.seedQuestion(run, model.OwnerQuestion{Kind: model.QuestionTool, Cause: model.StopWorker, Question: "status unknown?",
			Options: []model.Option{{Label: unknownKeepWaiting}, {Label: unknownCheckPane}}}, unknownKeepWaiting, "",
			model.AnsweredByOwner)
		h.seedAnswer(run, model.QuestionTool, "real one", "yes", "", model.AnsweredByOwner)
		got, err := h.handoverOf()
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"closed by the report", "pane only?", "status unknown?"} {
			if strings.Contains(got, bad) {
				t.Errorf("handover lists %q:\n%s", bad, got)
			}
		}
		if !strings.Contains(got, "real one → yes") {
			t.Errorf("handover lacks the real answer:\n%s", got)
		}
	})
	t.Run("AW-72_a_long_question_answer_and_note_are_cut_at_the_limit", func(t *testing.T) {
		h := answersHarness(t)
		long := strings.Repeat("x", 3*HandoverAnswerMax)
		h.seedAnswer(RunID("a1", 1), model.QuestionTool, long, long, long, model.AnsweredByOwner)
		got, err := h.handoverOf()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, strings.Repeat("x", HandoverAnswerMax+1)) || !strings.Contains(got, "…") {
			t.Errorf("handover keeps a long text whole:\n%s", got)
		}
	})
	t.Run("AW-72_an_unreadable_store_fails_the_handover", func(t *testing.T) {
		h, q := queryFaulted(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		err := h.failedOn(q, "FROM owner_questions", 0, func(ctx context.Context) error {
			_, err := h.s.handover(ctx, h.run(RunID("a1", 1)), "r")
			return err
		})
		if !errors.Is(err, errStoreFault) {
			t.Errorf("handover = %v, want the store fault", err)
		}
	})
}
