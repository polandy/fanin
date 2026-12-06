package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestSelfWidenedSC4 covers SCENARIOS SC-4: fanind's own widenings add up per task, and its decision keeps who
// took it.
func TestSelfWidenedSC4(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	var n, other int
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, task := range []model.TaskID{"t1", "t2"} {
			if err := tx.CreateTask(ctx, model.Task{ID: task, Project: cursorAlpha, Title: buildTitle,
				Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		if err := tx.AddSelfWidened(ctx, "t1", []string{"a.go", "b.go"}); err != nil {
			return err
		}
		if err := tx.AddSelfWidened(ctx, "t1", []string{"b.go", "c.go"}); err != nil {
			return err
		}
		var err error
		if n, err = tx.SelfWidened(ctx, "t1"); err != nil {
			return err
		}
		if other, err = tx.SelfWidened(ctx, "t2"); err != nil {
			return err
		}
		id, err = tx.AddDecision(ctx, model.Decision{TaskID: "t1", Question: "widen?", Chosen: 0, Why: "plain files",
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}, DecidedBy: model.ActorFanind})
		return err
	})
	if n != 3 || other != 0 {
		t.Errorf("SelfWidened = %d and %d, want 3 for t1 and 0 for t2", n, other)
	}
	d, err := s.Decision(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(model.ActorFanind, d.DecidedBy); diff != "" {
		t.Errorf("decided_by (-want +got):\n%s", diff)
	}
}
