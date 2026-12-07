package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

// TestAnswerInterventionOA52 covers SCENARIOS OA-52: only an owner answer that differs from the recommendation logs
// owner_intervened.
func TestAnswerInterventionOA52(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer string
		by     model.AnsweredBy
		want   int
	}{
		{"owner_off_recommendation", "later", model.AnsweredByOwner, 1},
		{"owner_matches_recommendation", "now", model.AnsweredByOwner, 0},
		{"fanin_off_recommendation", "later", model.AnsweredByFanin, 0},
		{"pane_off_recommendation", "later", model.AnsweredByPane, 0},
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

// TestStatsDataInterventionsOA52 covers SCENARIOS OA-52: StatsData reads the owner_intervened events of the window.
func TestStatsDataInterventionsOA52(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	for _, kind := range []string{model.InterventionTaskResume, model.InterventionHoldAdd} {
		clk.Advance(time.Minute)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerIntervened, Project: project, TaskID: "t1",
				Attrs: model.Attrs{model.AttrKind: kind}})
			return err
		})
	}
	got, err := s.StatsData(ctx, t0.Add(time.Minute), t0.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := []stats.InterventionRow{{TaskID: "t1", Project: project, Kind: model.InterventionHoldAdd, At: t0.Add(2 * time.Minute)}}
	if d := cmp.Diff(want, got.Interventions); d != "" {
		t.Errorf("interventions (-want +got):\n%s", d)
	}
}
