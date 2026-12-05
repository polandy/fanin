package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestDecisions covers SCENARIOS OA-40, OA-42, OA-43: a decision is stored open, resolved once, and read back.
func TestDecisions(t *testing.T) {
	ctx := context.Background()
	add := func(t *testing.T, s *Store, d model.Decision) string {
		t.Helper()
		var id string
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}); err != nil {
				return err
			}
			var err error
			id, err = tx.AddDecision(ctx, d)
			return err
		})
		return id
	}
	valid := model.Decision{TaskID: "t1", RunID: "r1", Project: cursorAlpha, Question: "parse or read?",
		Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"}
	t.Run("OA-40_add_stores_an_open_decision_and_one_event", func(t *testing.T) {
		s, _ := newStore(t)
		id := add(t, s, valid)
		got, err := s.Decision(ctx, id)
		if err != nil || got.State != model.DecisionOpen || got.Chosen != 1 || len(got.Options) != 2 {
			t.Fatalf("Decision = %+v, %v; want it open with 2 options", got, err)
		}
		evs, err := s.Events(ctx, "t1")
		if err != nil || len(evs) != 2 || evs[1].Type != model.EventWorkerDecided {
			t.Errorf("events = %+v, %v; want task_created then worker_decided", evs, err)
		}
	})
	t.Run("OA-46_important_decisions_are_listed_first_and_keep_the_flag", func(t *testing.T) {
		s, _ := newStore(t)
		first := add(t, s, valid)
		imp := valid
		imp.Important = true
		var second string
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			second, err = tx.AddDecision(ctx, imp)
			return err
		})
		ds, err := s.Decisions(ctx, true)
		if err != nil || len(ds) != 2 || ds[0].ID != second || !ds[0].Important || ds[1].ID != first || ds[1].Important {
			t.Errorf("Decisions = %+v, %v; want the important one first", ds, err)
		}
	})
	t.Run("OA-40_an_invalid_decision_is_refused_and_stores_nothing", func(t *testing.T) {
		s, _ := newStore(t)
		bad := valid
		bad.Why = ""
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}); err != nil {
				return err
			}
			_, err := tx.AddDecision(ctx, bad)
			return err
		})
		if !errors.Is(err, model.ErrInvalidDecision) {
			t.Fatalf("err = %v, want ErrInvalidDecision", err)
		}
		if ds, err := s.Decisions(ctx, false); err != nil || len(ds) != 0 {
			t.Errorf("decisions = %+v, %v; want none", ds, err)
		}
	})
	t.Run("OA-42_resolve_moves_it_out_of_the_open_list", func(t *testing.T) {
		s, _ := newStore(t)
		id := add(t, s, valid)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.ResolveDecision(ctx, id, model.DecisionOverturned, "use read", "alpha-2")
		})
		got, err := s.Decision(ctx, id)
		if err != nil || got.State != model.DecisionOverturned || got.Text != "use read" || got.FollowUp != "alpha-2" || got.ResolvedAt.IsZero() {
			t.Fatalf("Decision = %+v, %v", got, err)
		}
		open, err := s.Decisions(ctx, true)
		all, err2 := s.Decisions(ctx, false)
		if err != nil || err2 != nil || len(open) != 0 || len(all) != 1 {
			t.Errorf("open %d, all %d, errs %v %v; want 0 and 1", len(open), len(all), err, err2)
		}
	})
	t.Run("OA-43_a_resolved_unknown_or_bad_state_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		id := add(t, s, valid)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.ResolveDecision(ctx, id, model.DecisionConfirmed, "", "")
		})
		for name, c := range map[string]struct {
			id    string
			state model.DecisionState
			want  error
		}{
			"again":   {id, model.DecisionOverturned, ErrNotFound},
			"unknown": {usageUnknown, model.DecisionConfirmed, ErrNotFound},
			"state":   {id, model.DecisionOpen, ErrInvalid},
		} {
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				return tx.ResolveDecision(ctx, c.id, c.state, "x", "")
			})
			if !errors.Is(err, c.want) {
				t.Errorf("%s: err = %v, want %v", name, err, c.want)
			}
		}
		if _, err := s.Decision(ctx, usageUnknown); !errors.Is(err, ErrNotFound) {
			t.Errorf("Decision(nope) = %v, want ErrNotFound", err)
		}
		var viaTx model.Decision
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			viaTx, err = tx.Decision(ctx, id)
			return err
		})
		if d := cmp.Diff(model.DecisionConfirmed, viaTx.State); d != "" {
			t.Errorf("tx.Decision state (-want +got):\n%s", d)
		}
	})
	t.Run("OA-40_a_decision_of_an_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AddDecision(ctx, valid)
			return err
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("OA-42_a_corrupt_row_is_an_error_never_a_decision", func(t *testing.T) {
		for name, set := range map[string]string{"state": "state = 'bogus'", "options": "options = 'not json'"} {
			s, _ := newStore(t)
			id := add(t, s, valid)
			if _, err := s.db.ExecContext(ctx, "UPDATE decisions SET "+set+" WHERE id = ?", id); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Decision(ctx, id); err == nil {
				t.Errorf("%s: Decision read a corrupt row", name)
			}
			if _, err := s.Decisions(ctx, false); err == nil {
				t.Errorf("%s: Decisions read a corrupt row", name)
			}
		}
	})
}
