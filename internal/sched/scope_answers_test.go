package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	ffQuestion = "alpha a1: widen to playwright.config.ts for Firefox e2e, or drop Firefox?"
	ffDrop     = "Drop Firefox"
)

// answerScope stores a scope question of task a1 and its answer by who.
func (h *harness) answerScope(answer string, by model.AnsweredBy) {
	h.t.Helper()
	h.addTask(ownerTask("a1"))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		id, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", Kind: model.QuestionScope, Question: ffQuestion,
			WidenPaths: []string{"playwright.config.ts"},
			Options:    []model.Option{{Label: model.ScopeWiden}, {Label: ffDrop}}})
		if err != nil {
			return err
		}
		return tx.AnswerQuestion(ctx, id, answer, by)
	})
}

// see SCENARIOS SC-28
func TestScopeAnswersReachTheNextRun(t *testing.T) {
	parallel(t)
	specOf := func(h *harness) (string, error) {
		var out string
		var err error
		h.onLoop(func(ctx context.Context) {
			var spec runtime.RunSpec
			task := h.task("a1")
			spec, _, err = h.s.spec(ctx, h.cfg.Projects[0], task, "", "", "")
			out = spec.Prompt
		})
		return out, err
	}
	t.Run("SC-28_a_dropping_answer_is_in_the_next_run_prompt", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.answerScope(ffDrop, model.AnsweredByOwner)
		got, err := specOf(h)
		if err != nil {
			t.Fatal(err)
		}
		if want := ffQuestion + " → " + ffDrop; !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	})
	t.Run("SC-28_a_widening_answer_is_not_recorded_in_the_prompt", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.answerScope(model.ScopeWiden, model.AnsweredByOwner)
		got, err := specOf(h)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "Owner answers") {
			t.Errorf("prompt has an owner answers block for a widening:\n%s", got)
		}
	})
	t.Run("SC-28_an_unreadable_answer_record_refuses_the_spawn", func(t *testing.T) {
		h, q := queryFaulted(t, testConfig())
		h.start()
		h.answerScope(ffDrop, model.AnsweredByOwner)
		err := h.failedOn(q, "FROM owner_questions", 0, func(ctx context.Context) error {
			_, _, err := h.s.spec(ctx, h.cfg.Projects[0], h.task("a1"), "", "", "")
			return err
		})
		if !errors.Is(err, errStoreFault) {
			t.Errorf("spec = %v, want the store fault", err)
		}
	})
}
