package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestLR25StoreReads: see SCENARIOS LR-25; the diagnosis rows, the tasks per project and the newest events of a key.
func TestLR25StoreReads(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	key := "answer:" + string(model.QuestionTranscript) + ":" + model.AnswerSlug(nowLabel)
	start := clk.Now()
	ask := func(id model.TaskID, p string, by model.AnsweredBy) {
		seedCauseTask(t, s, id, p)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			q := question(id)
			qid, err := tx.AskQuestion(ctx, q)
			if err != nil {
				return err
			}
			return tx.AnswerQuestion(ctx, qid, nowLabel, by)
		})
		clk.Advance(time.Minute)
	}
	ask("t1", "p", model.AnsweredByOwner)
	ask("t2", "p", model.AnsweredByOwner)
	ask("t3", "q", model.AnsweredByOwner)
	ask("t4", "q", model.AnsweredByFanin)
	seedCauseEvent(t, s, model.EventOwnerIntervened, "q", "t3", model.Attrs{model.AttrKind: model.InterventionHoldLift})
	mustUpdate(t, s)
	end := clk.Now()

	t.Run("LR-25_projects_count_owner_answers_only", func(t *testing.T) {
		got, err := s.CauseProjects(ctx, key, start.Add(-time.Second), end)
		want := []model.CauseProject{{Project: "p", Tasks: 2}, {Project: "q", Tasks: 1}}
		if d := cmp.Diff(want, got); err != nil || d != "" {
			t.Errorf("CauseProjects = %v (-want +got):\n%s", err, d)
		}
	})
	t.Run("LR-25_route_counts_owner_answers_only", func(t *testing.T) {
		got, err := s.RouteCauses(ctx, start.Add(-time.Second), end)
		want := []model.CauseCount{{Key: key, Tasks: 3, Events: 3},
			{Key: "owner:" + model.InterventionHoldLift, Tasks: 1, Events: 1}}
		if d := cmp.Diff(want, got); err != nil || d != "" {
			t.Errorf("RouteCauses = %v (-want +got):\n%s", err, d)
		}
	})
	t.Run("LR-25_events_newest_first_quote_the_question_text_or_command", func(t *testing.T) {
		got, err := s.CauseEvents(ctx, key, start.Add(-time.Second), end, 2)
		if err != nil || len(got) != 2 || got[0].TaskID != "t3" || got[1].TaskID != "t2" ||
			got[0].Text != question("t3").Question {
			t.Fatalf("CauseEvents = %v, %v", got, err)
		}
		own, err := s.CauseEvents(ctx, "owner:"+model.InterventionHoldLift, start.Add(-time.Second), end, 5)
		if err != nil || len(own) != 1 || own[0].Text != model.InterventionCommand(model.InterventionHoldLift) {
			t.Errorf("CauseEvents of the owner kind = %v, %v", own, err)
		}
	})
	t.Run("LR-25_a_diagnosis_row_takes_any_cause_and_has_no_after", func(t *testing.T) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "d1", Project: fixTask, Title: "d", Shape: model.ShapeAnalysis}); err != nil {
				return err
			}
			if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: "d1", Project: fixTask, Cause: model.RedCause(key), Count: 10,
				Threshold: 10, Window: time.Hour, Kind: model.LearnDiagnosis}); err != nil {
				return err
			}
			if err := tx.MarkLearnMerged(ctx, "d1", "abc"); err != nil {
				return err
			}
			return nil
		})
		rows, err := s.LearnRows(ctx, fixTask, clk.Now())
		if err != nil || len(rows) != 1 || rows[0].After != nil {
			t.Errorf("LearnRows = %+v, %v; want one row without After", rows, err)
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.CreateLearn(ctx, model.LearnTask{TaskID: "d1", Project: fixTask, Kind: model.LearnDiagnosis})
		})
		if err == nil {
			t.Error("CreateLearn without a cause = nil, want an error")
		}
	})
}
