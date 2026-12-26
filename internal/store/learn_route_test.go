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
	const key = "answer:stuck:retry-gate"
	start := clk.Now()
	for i, p := range []string{"p", "p", "q"} {
		id := model.TaskID("t" + string(rune('1'+i)))
		seedCauseTask(t, s, id, p)
		seedCauseEvent(t, s, model.EventQuestionAnswered, p, id, model.Attrs{model.AttrCause: "stuck", model.AttrAnswer: "retry-gate"})
		clk.Advance(time.Minute)
	}
	seedCauseEvent(t, s, model.EventOwnerIntervened, "q", "t3", model.Attrs{model.AttrKind: model.InterventionHoldLift})
	mustUpdate(t, s)
	end := clk.Now()

	t.Run("LR-25_projects_most_tasks_first", func(t *testing.T) {
		got, err := s.CauseProjects(ctx, key, start.Add(-time.Second), end)
		want := []model.CauseProject{{Project: "p", Tasks: 2}, {Project: "q", Tasks: 1}}
		if d := cmp.Diff(want, got); err != nil || d != "" {
			t.Errorf("CauseProjects = %v (-want +got):\n%s", err, d)
		}
	})
	t.Run("LR-25_events_newest_first_with_text_or_command", func(t *testing.T) {
		got, err := s.CauseEvents(ctx, key, start.Add(-time.Second), end, 2)
		if err != nil || len(got) != 2 || got[0].TaskID != "t3" || got[1].TaskID != "t2" {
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
			if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: "d1", Project: fixTask, Cause: key, Count: 10,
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
