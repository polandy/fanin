package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const (
	typeSomething = "Type something."
	optCards      = "Cards"
)

// askTextDialog opens a dialog whose last option is the free-text one.
func (e *env) askTextDialog(t *testing.T, labels ...string) {
	t.Helper()
	if _, err := e.svc.AskDialog(context.Background(), Dialog{TaskID: taskID, RunID: runID, Text: "Which layout?",
		Options: labels}); err != nil {
		t.Fatalf("AskDialog: %v", err)
	}
}

func TestAnswerText(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-21_text_picks_the_free_text_option_and_is_typed", func(t *testing.T) {
		e := newEnv(t)
		e.askTextDialog(t, optCards, "Table", typeSomething)
		d, err := e.svc.AnswerText(ctx, taskID, "", "a list", Ref{})
		if err != nil {
			t.Fatal(err)
		}
		if len(e.del.got) != 1 || e.del.got[0].Mode != DeliverKey || e.del.got[0].Option != 3 ||
			e.del.got[0].Typed != "a list" {
			t.Fatalf("deliveries %+v, want key 3 and the typed text", e.del.got)
		}
		if want := typeSomething + ": a list"; d.Recorded() != want {
			t.Errorf("recorded = %q, want %q", d.Recorded(), want)
		}
		evs := e.events(t, model.EventQuestionAnswered)
		if len(evs) != 1 || !strings.Contains(evs[0], "a list") {
			t.Errorf("answer events %v, want one naming the text", evs)
		}
	})
	t.Run("OA-21_text_with_the_free_text_option_number", func(t *testing.T) {
		e := newEnv(t)
		e.askTextDialog(t, optCards, typeSomething, "Chat about this")
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "why cards?", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.del.got[0]; got.Option != 3 || got.Typed != "why cards?" {
			t.Errorf("delivery %+v, want option 3 with text", got)
		}
	})
	t.Run("OA-21_failure_paths_refuse_and_send_nothing", func(t *testing.T) {
		for _, c := range []struct {
			name    string
			labels  []string
			raw     string
			text    string
			wantMsg string
		}{
			{"text_without_a_free_text_option", []string{optCards, "Table"}, "", "x", "no free-text option"},
			{"text_with_a_plain_option", []string{optCards, typeSomething}, "1", "x", "not a free-text option"},
			{"free_text_option_without_text", []string{optCards, typeSomething}, "2", "", "--text"},
			{"free_text_in_the_answer", []string{optCards, typeSomething}, "hello", "", "takes only an option number"},
		} {
			t.Run(c.name, func(t *testing.T) {
				e := newEnv(t)
				e.askTextDialog(t, c.labels...)
				_, err := e.svc.AnswerText(ctx, taskID, c.raw, c.text, Ref{})
				if !errors.Is(err, ErrInvalidAnswer) || !strings.Contains(err.Error(), c.wantMsg) {
					t.Fatalf("AnswerText = %v, want ErrInvalidAnswer containing %q", err, c.wantMsg)
				}
				if len(e.del.got) != 0 || len(e.events(t, model.EventQuestionAnswered)) != 0 {
					t.Errorf("sent %v; want nothing sent or recorded", e.del.got)
				}
			})
		}
	})
}
