package store

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// TestDecisions covers SCENARIOS OA-40, OA-42, OA-43: a decision is stored pending, resolved once, and read back.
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
	t.Run("OA-40_add_stores_a_pending_decision_and_one_event", func(t *testing.T) {
		s, _ := newStore(t)
		id := add(t, s, valid)
		got, err := s.Decision(ctx, id)
		if err != nil || got.State != model.DecisionPending || got.Chosen != 1 || len(got.Options) != 2 {
			t.Fatalf("Decision = %+v, %v; want it pending with 2 options", got, err)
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
			"again":   {id, model.DecisionConfirmed, ErrNotFound},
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

// decisionRig is a store with task t1 and one pending decision of it.
func decisionRig(t *testing.T) (*Store, string) {
	t.Helper()
	s, _ := newStore(t)
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}); err != nil {
			return err
		}
		var err error
		id, err = tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
		return err
	})
	return s, id
}

// reviewedEvents are the decision_reviewed details of task t1.
func reviewedEvents(t *testing.T, s *Store) []string {
	t.Helper()
	evs, err := s.Events(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventDecisionReviewed {
			out = append(out, ev.Detail)
		}
	}
	return out
}

// TestDecisionSettleOA96 covers SCENARIOS OA-96, OA-97: a merge confirms a task's decisions, an end without one voids them.
func TestDecisionSettleOA96(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-96_the_merge_confirms_the_decision_by_merge_with_the_pr", func(t *testing.T) {
		s, id := decisionRig(t)
		var n int
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			n, err = tx.ConfirmMergedDecisions(ctx, "t1", 42)
			return err
		})
		got, err := s.Decision(ctx, id)
		if err != nil || n != 1 || got.State != model.DecisionConfirmed || got.ResolvedBy != model.ResolvedByMerge ||
			got.PR != 42 || got.ResolvedAt.IsZero() {
			t.Fatalf("Decision = %+v, %v, n %d; want it confirmed by merge of PR 42", got, err, n)
		}
		want := []string{"decision " + id + " confirmed by merge of PR #42"}
		if diff := cmp.Diff(want, reviewedEvents(t, s)); diff != "" {
			t.Errorf("decision_reviewed (-want +got):\n%s", diff)
		}
		if open, err := s.Decisions(ctx, true); err != nil || len(open) != 0 {
			t.Errorf("unsettled = %+v, %v; want none", open, err)
		}
	})
	t.Run("OA-97_cancel_without_merge_voids_the_decision", func(t *testing.T) {
		s, id := decisionRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "")
		})
		got, err := s.Decision(ctx, id)
		if err != nil || got.State != model.DecisionVoid || got.ResolvedBy != model.ResolvedByEnd {
			t.Fatalf("Decision = %+v, %v; want it void by task end", got, err)
		}
		if ds, err := s.TaskDecisions(ctx, "t1"); err != nil || len(ds) != 0 {
			t.Errorf("TaskDecisions = %+v, %v; want none after void", ds, err)
		}
		if len(reviewedEvents(t, s)) != 1 {
			t.Errorf("decision_reviewed = %v, want one", reviewedEvents(t, s))
		}
	})
	t.Run("OA-96_a_later_merge_confirms_a_void_decision_but_never_an_overturned_one", func(t *testing.T) {
		s, id := decisionRig(t)
		var other string
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			if other, err = tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Question: "keep?",
				Options: []model.Option{{Label: "keep"}, {Label: "drop"}}, Chosen: 0, Why: "simpler"}); err != nil {
				return err
			}
			if err := tx.ResolveDecision(ctx, other, model.DecisionOverturned, "drop it", ""); err != nil {
				return err
			}
			_, err = tx.closeDecisions(ctx, "t1", model.DecisionVoid, model.ResolvedByEnd, 0, model.DecisionPending)
			return err
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.ConfirmMergedDecisions(ctx, "t1", 7)
			return err
		})
		if got, err := s.Decision(ctx, id); err != nil || got.State != model.DecisionConfirmed {
			t.Errorf("void decision = %+v, %v; want confirmed", got, err)
		}
		if got, err := s.Decision(ctx, other); err != nil || got.State != model.DecisionOverturned {
			t.Errorf("overturned decision = %+v, %v; want it still overturned", got, err)
		}
	})
	t.Run("OA-96_the_owner_may_overturn_a_confirmed_decision_but_not_a_void_one", func(t *testing.T) {
		s, id := decisionRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.ConfirmMergedDecisions(ctx, "t1", 3)
			return err
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.ResolveDecision(ctx, id, model.DecisionOverturned, "use read", "t2")
		})
		if got, err := s.Decision(ctx, id); err != nil || got.State != model.DecisionOverturned || got.FollowUp != "t2" {
			t.Errorf("Decision = %+v, %v; want overturned with follow-up t2", got, err)
		}
		v, vid := decisionRig(t)
		mustTx(t, v, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "") })
		err := v.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.ResolveDecision(ctx, vid, model.DecisionOverturned, "x", "")
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("overturn of a void decision = %v, want ErrNotFound", err)
		}
	})
}

// TestLegacyDecisionsOA98 covers SCENARIOS OA-98: an open decision left from before is confirmed at open and logged.
func TestLegacyDecisionsOA98(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-98_open_confirms_each_legacy_open_decision_once", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		s := openStore(t, path, clk)
		var id string
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}); err != nil {
				return err
			}
			var err error
			id, err = tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Question: "parse or read?",
				Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
			return err
		})
		if _, err := s.db.ExecContext(ctx, `UPDATE decisions SET state = 'open' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		var logged bytes.Buffer
		for range 2 {
			again, err := Open(ctx, path, clk, WithLogger(slog.New(slog.NewTextHandler(&logged, nil))))
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			got, err := again.Decision(ctx, id)
			if err != nil || got.State != model.DecisionConfirmed || got.ResolvedBy != model.ResolvedByMigration {
				t.Errorf("Decision = %+v, %v; want confirmed by migration", got, err)
			}
			if d := reviewedEvents(t, again); len(d) != 1 || !strings.Contains(d[0], "by migration") {
				t.Errorf("decision_reviewed = %v, want one by migration", d)
			}
			if err := again.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if !strings.Contains(logged.String(), "decisions=1") || strings.Count(logged.String(), "confirmed the open worker decisions") != 1 {
			t.Errorf("log = %q, want one line with decisions=1", logged.String())
		}
	})
}

// TestDecisionSettleFaultsOA96 covers SCENARIOS OA-96..OA-98 failure paths: a failed write is an error and rolls back.
func TestDecisionSettleFaultsOA96(t *testing.T) {
	ctx := context.Background()
	fault := func(t *testing.T, s *Store, trigger string) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, trigger); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("OA-96_a_failed_confirm_is_an_error_and_keeps_the_decision_pending", func(t *testing.T) {
		s, id := decisionRig(t)
		fault(t, s, `CREATE TRIGGER f BEFORE UPDATE ON decisions BEGIN SELECT RAISE(ABORT, 'injected'); END`)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.ConfirmMergedDecisions(ctx, "t1", 1)
			return err
		})
		if err == nil {
			t.Fatal("ConfirmMergedDecisions = nil, want the write error")
		}
		if got, err := s.Decision(ctx, id); err != nil || got.State != model.DecisionPending {
			t.Errorf("Decision = %+v, %v; want still pending", got, err)
		}
	})
	t.Run("OA-96_a_failed_event_is_an_error", func(t *testing.T) {
		s, _ := decisionRig(t)
		fault(t, s, `CREATE TRIGGER f BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = 'decision_reviewed')
			BEGIN SELECT RAISE(ABORT, 'injected'); END`)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.ConfirmMergedDecisions(ctx, "t1", 1)
			return err
		})
		if err == nil {
			t.Fatal("ConfirmMergedDecisions = nil, want the event error")
		}
	})
	t.Run("OA-97_a_failed_void_fails_the_state_change", func(t *testing.T) {
		s, _ := decisionRig(t)
		fault(t, s, `CREATE TRIGGER f BEFORE UPDATE ON decisions BEGIN SELECT RAISE(ABORT, 'injected'); END`)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "")
		})
		if err == nil {
			t.Fatal("SetTaskState = nil, want the void error")
		}
		if got, err := s.Task(ctx, "t1"); err != nil || got.State == model.TaskCanceled {
			t.Errorf("task = %+v, %v; want the cancel rolled back", got.State, err)
		}
	})
	t.Run("OA-98_a_failed_legacy_confirm_fails_the_open", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		s := openStore(t, path, clk)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}); err != nil {
				return err
			}
			_, err := tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Question: "parse or read?",
				Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
			return err
		})
		fault(t, s, `UPDATE decisions SET state = 'open'`)
		fault(t, s, `CREATE TRIGGER f BEFORE UPDATE ON decisions BEGIN SELECT RAISE(ABORT, 'injected'); END`)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if again, err := Open(ctx, path, clk); err == nil {
			closeOnCleanup(t, again)
			t.Fatal("Open = nil, want the legacy confirm error")
		}
	})
}

// TestDecisionsPageAC35 covers SCENARIOS AC-35 at the store: a bad cursor is ErrInvalid, a text with LIKE wildcards
// matches itself only, and SetDecisionSpec of an unknown decision is ErrNotFound.
const badCursor = "not-a-cursor"

func TestDecisionsPageAC35(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}); err != nil {
			return err
		}
		_, err := tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Project: cursorAlpha, Question: "100% sure?",
			Options: []model.Option{{Label: "a"}, {Label: "b"}}, Chosen: 0, Why: "w"})
		return err
	})
	t.Run("AC-35_a_bad_cursor_is_invalid", func(t *testing.T) {
		if _, err := s.DecisionsPage(ctx, DecisionQuery{Before: badCursor, Limit: 5}); !errors.Is(err, ErrInvalid) {
			t.Errorf("DecisionsPage(before=nope) = %v, want ErrInvalid", err)
		}
	})
	t.Run("AC-35_wildcards_in_the_text_match_literally", func(t *testing.T) {
		for text, want := range map[string]int{"100%": 1, "%": 1, "_": 0, "10_%": 0} {
			page, err := s.DecisionsPage(ctx, DecisionQuery{Text: text, Limit: 5})
			if err != nil || len(page.Decisions) != want {
				t.Errorf("text %q = %d decisions, %v; want %d", text, len(page.Decisions), err, want)
			}
		}
	})
	t.Run("AC-36_the_spec_of_an_unknown_decision_is_not_found", func(t *testing.T) {
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SetDecisionSpec(ctx, "nope", "p", "a") })
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("SetDecisionSpec = %v, want ErrNotFound", err)
		}
	})
	t.Run("AC-36_the_spec_is_recorded_and_every_state_is_read_back", func(t *testing.T) {
		var id string
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			ds, err := tx.tx.QueryContext(ctx, `SELECT id FROM decisions LIMIT 1`)
			if err != nil {
				return err
			}
			defer func() { _ = ds.Close() }()
			if !ds.Next() {
				return errors.New("no decision")
			}
			if err := ds.Scan(&id); err != nil {
				return err
			}
			if err := ds.Close(); err != nil {
				return err
			}
			return tx.SetDecisionSpec(ctx, id, "docs/spec.md", "section")
		})
		all, err := s.AllTaskDecisions(ctx, "t1")
		if err != nil || len(all) != 1 || all[0].SpecPath != "docs/spec.md" || all[0].SpecAnchor != "section" {
			t.Errorf("AllTaskDecisions = %+v, %v; want the decision with its spec path and anchor", all, err)
		}
	})
	t.Run("AC-35_an_unreadable_store_is_an_error", func(t *testing.T) {
		closed, _ := newStore(t)
		if err := closed.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := closed.DecisionsPage(ctx, DecisionQuery{Limit: 5}); err == nil {
			t.Error("DecisionsPage on a closed store = nil, want an error")
		}
		if _, err := closed.AllTaskDecisions(ctx, "t1"); err == nil {
			t.Error("AllTaskDecisions on a closed store = nil, want an error")
		}
		if _, err := closed.TaskDecisions(ctx, "t1"); err == nil {
			t.Error("TaskDecisions on a closed store = nil, want an error")
		}
	})
}
