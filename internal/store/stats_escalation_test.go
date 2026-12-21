package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestModelEscalationRowsMC12 covers SCENARIOS MC-12 in the store: the stats data carries each model_escalated
// event with its project, task and the level it reached.
func TestModelEscalationRowsMC12(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	from := clk.Now()
	clk.Advance(time.Minute)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventModelEscalated, Project: project, TaskID: "t1",
			Attrs: model.Attrs{model.AttrFrom: "haiku", model.AttrTo: "sonnet",
				model.AttrReason: string(model.EscalateFixRounds), model.AttrModelLevel: "1"}})
		return err
	})
	d, err := s.statsDataUncached(ctx, from, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	want := []model.EscalationRow{{TaskID: "t1", Project: project, Level: "1", At: clk.Now()}}
	if diff := cmp.Diff(want, d.Escalations); diff != "" {
		t.Errorf("escalations (-want +got):\n%s", diff)
	}
}
