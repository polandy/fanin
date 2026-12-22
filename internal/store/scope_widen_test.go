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
		if n, err = tx.SelfWidened(ctx, "t1", 0); err != nil {
			return err
		}
		if other, err = tx.SelfWidened(ctx, "t2", 0); err != nil {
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

// see SCENARIOS SC-39
func TestSelfWidenedRoundSC39(t *testing.T) {
	t.Run("SC-39_only_files_added_after_the_event_count", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, task("t1")); err != nil {
				return err
			}
			return tx.AddSelfWidened(ctx, "t1", []string{"a.go", "b.go"})
		})
		var since int64
		var before, after, all int
		mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
			if since, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: "p", TaskID: "t1",
				Detail: "red #7: ci"}); err != nil {
				return err
			}
			if before, err = tx.SelfWidened(ctx, "t1", since); err != nil {
				return err
			}
			if _, err = tx.AppendEvent(ctx, model.Event{Type: model.EventScopeWidened, Project: "p", TaskID: "t1"}); err != nil {
				return err
			}
			if err = tx.AddSelfWidened(ctx, "t1", []string{"b.go", "c.go"}); err != nil {
				return err
			}
			if after, err = tx.SelfWidened(ctx, "t1", since); err != nil {
				return err
			}
			all, err = tx.SelfWidened(ctx, "t1", 0)
			return err
		})
		if before != 0 || after != 2 || all != 3 {
			t.Errorf("SelfWidened = %d before, %d after, %d in all; want 0, 2 and 3", before, after, all)
		}
	})
	t.Run("SC-39_a_closed_transaction_is_an_error", func(t *testing.T) {
		ctx := context.Background()
		s, _ := newStore(t)
		var kept *Tx
		mustTx(t, s, func(_ context.Context, tx *Tx) error { kept = tx; return nil })
		if _, err := kept.TaskEventsOfType(ctx, "t1", model.EventGateVerdict); err == nil {
			t.Error("TaskEventsOfType = nil, want an error")
		}
		if _, err := kept.SelfWidened(ctx, "t1", 0); err == nil {
			t.Error("SelfWidened = nil, want an error")
		}
		if err := kept.AddSelfWidened(ctx, "t1", []string{"a.go"}); err == nil {
			t.Error("AddSelfWidened = nil, want an error")
		}
	})
}
