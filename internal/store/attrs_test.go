package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestEventAttrs: the store writes attrs with the event and reads them back; a key its type does not allow is
// refused (SCENARIOS EA-1, EA-2).
func TestEventAttrs(t *testing.T) {
	t.Run("EA-1_attrs_round_trip", func(t *testing.T) {
		s, _ := newStore(t)
		want := model.Attrs{model.AttrVerdict: string(model.VerdictRed), model.AttrReason: string(model.ReasonConflict)}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, Attrs: want})
			return err
		})
		evs, err := s.EventsAfter(context.Background(), 0, 10)
		if err != nil || len(evs) != 1 {
			t.Fatalf("EventsAfter = %v, %v; want one event", evs, err)
		}
		if diff := cmp.Diff(want, evs[0].Attrs); diff != "" {
			t.Errorf("attrs (-want +got):\n%s", diff)
		}
	})
	t.Run("EA-1_event_without_attrs_reads_nil", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project})
			return err
		})
		evs, err := s.EventsAfter(context.Background(), 0, 10)
		if err != nil || len(evs) != 1 || evs[0].Attrs != nil {
			t.Errorf("EventsAfter = %v, %v; want one event without attrs", evs, err)
		}
	})
	t.Run("EA-2_unknown_key_is_refused_and_nothing_is_written", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: project,
				Attrs: model.Attrs{"colour": "red"}})
			return err
		})
		if !errors.Is(err, ErrInvalid) || !errors.Is(err, model.ErrInvalidAttrs) {
			t.Fatalf("AppendEvent error = %v, want ErrInvalid wrapping ErrInvalidAttrs", err)
		}
		if evs, _ := s.EventsAfter(context.Background(), 0, 10); len(evs) != 0 {
			t.Errorf("events = %v, want none", evs)
		}
	})
	t.Run("EA-2_unreadable_stored_attrs_are_corrupt", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project})
			return err
		})
		if _, err := s.db.Exec(`UPDATE events SET attrs = '{"kind":"nap"}'`); err != nil {
			t.Fatalf("corrupt attrs: %v", err)
		}
		if _, err := s.EventsAfter(context.Background(), 0, 10); err == nil {
			t.Error("EventsAfter on unreadable attrs returned no error, want one")
		}
	})
}

// TestQuestionEventAttrs: question_asked and question_answered record the question's class and its answerer
// (SCENARIOS EA-5).
func TestQuestionEventAttrs(t *testing.T) {
	cases := []struct {
		name     string
		kind     model.QuestionKind
		by       model.AnsweredBy
		class    model.QuestionClass
		answerer model.Answerer
	}{
		{"EA-5_tool_question_answered_by_the_owner", model.QuestionTool, model.AnsweredByOwner, model.QuestionReal,
			model.AnswererOwner},
		{"EA-5_stalled_question_is_an_artefact", model.QuestionStalled, model.AnsweredByOwner,
			model.QuestionArtefact, model.AnswererOwner},
		{"EA-5_pane_answer_is_the_orchestrator", model.QuestionTranscript, model.AnsweredByPane, model.QuestionReal,
			model.AnswererOrchestrator},
		{"EA-5_fanin_close_is_auto", model.QuestionStuck, model.AnsweredByFanin, model.QuestionReal,
			model.AnswererAuto},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			var qid string
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				if err := tx.CreateTask(ctx, task("t1")); err != nil {
					return err
				}
				id, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "t1", Kind: tc.kind, AllowText: true,
					Question: "q", Options: []model.Option{{Label: "a"}, {Label: "b"}}})
				if err != nil {
					return err
				}
				qid = id
				return tx.AnswerQuestion(ctx, id, "a", tc.by)
			})
			evs, err := s.Events(context.Background(), "t1")
			if err != nil {
				t.Fatalf("Events: %v", err)
			}
			got := map[model.EventType]model.Attrs{}
			for _, ev := range evs {
				got[ev.Type] = ev.Attrs
			}
			wantAsked := model.Attrs{model.AttrKind: string(tc.class), model.AttrQuestion: qid,
				model.AttrTaskRevision: "1"}
			wantAnswered := model.Attrs{model.AttrKind: string(tc.class), model.AttrAnsweredBy: string(tc.answerer),
				model.AttrCause: string(tc.kind), model.AttrAnswer: "a", model.AttrQuestion: qid}
			if diff := cmp.Diff(wantAsked, got[model.EventQuestionAsked]); diff != "" {
				t.Errorf("question_asked attrs (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(wantAnswered, got[model.EventQuestionAnswered]); diff != "" {
				t.Errorf("question_answered attrs (-want +got):\n%s", diff)
			}
		})
	}
}
