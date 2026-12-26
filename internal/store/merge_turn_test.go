package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// gatingTasks creates ids in gating.
func gatingTasks(t *testing.T, s *Store, ids ...string) {
	t.Helper()
	createTasks(t, s, ids...)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, id := range ids {
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
				if err := tx.SetTaskState(ctx, model.TaskID(id), st, ""); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func enterLine(t *testing.T, s *Store, ids ...model.TaskID) {
	t.Helper()
	for _, id := range ids {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.EnterMergeLine(ctx, project, id) })
	}
}

func mergeTurns(t *testing.T, s *Store) []model.MergeTurn {
	t.Helper()
	turns, err := s.MergeTurns(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return turns
}

// lineIDs are the tasks of the merge line, the one with the turn first.
func lineIDs(t *testing.T, s *Store) []model.TaskID {
	t.Helper()
	var ids []model.TaskID
	for _, m := range model.MergeLineOf(mergeTurns(t, s), project) {
		ids = append(ids, m.TaskID)
	}
	return ids
}

// see SCENARIOS MG-44
func TestMergeLineSurvivesRestart(t *testing.T) {
	path, clk := filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0)
	s := openStore(t, path, clk)
	gatingTasks(t, s, "a1", "b2", "c3")
	enterLine(t, s, "b2", "a1", "c3", "b2")
	clk.Advance(time.Minute)
	take := func(ctx context.Context, tx *Tx) error { return tx.TakeMergeTurn(ctx, "a1") }
	mustTx(t, s, take)
	clk.Advance(time.Minute)
	mustTx(t, s, take)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, path, clk)
	want := []model.MergeTurn{{TaskID: "b2", Project: project, Position: 1, EnteredAt: t0},
		{TaskID: "a1", Project: project, Position: 2, EnteredAt: t0, Since: t0.Add(time.Minute)},
		{TaskID: "c3", Project: project, Position: 3, EnteredAt: t0}}
	if diff := cmp.Diff(want, mergeTurns(t, s)); diff != "" {
		t.Errorf("MG-44: line after the restart (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]model.TaskID{"a1", "b2", "c3"}, lineIDs(t, s)); diff != "" {
		t.Errorf("MG-45: the task with the turn is not first (-want +got):\n%s", diff)
	}
}

// see SCENARIOS MG-46, MG-47
func TestMergeTurnGivenUp(t *testing.T) {
	s, _ := newStore(t)
	gatingTasks(t, s, "a1", "b2", "c3")
	enterLine(t, s, "a1", "b2", "c3")
	do := func(step func(ctx context.Context, tx *Tx) error, want ...model.TaskID) {
		t.Helper()
		mustTx(t, s, step)
		if diff := cmp.Diff(want, lineIDs(t, s)); diff != "" {
			t.Errorf("line (-want +got):\n%s", diff)
		}
	}
	do(func(ctx context.Context, tx *Tx) error { return tx.TakeMergeTurn(ctx, "a1") }, "a1", "b2", "c3")
	do(func(ctx context.Context, tx *Tx) error { return tx.ParkMergeTurn(ctx, "a1") }, "b2", "c3")
	if _, ok := model.MergeLineOf(mergeTurns(t, s), project).Holder(); ok {
		t.Error("MG-46: a parked task still has the turn")
	}
	do(func(ctx context.Context, tx *Tx) error { return tx.EnterMergeLine(ctx, project, "a1") }, "a1", "b2", "c3")
	do(func(ctx context.Context, tx *Tx) error { return tx.RequeueMergeTurn(ctx, "a1") }, "b2", "c3")
	do(func(ctx context.Context, tx *Tx) error { return tx.EnterMergeLine(ctx, project, "a1") }, "b2", "c3", "a1")
	do(func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "b2", model.TaskRunning, "red") },
		"c3", "a1")
	do(func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, "b2", model.TaskGating, ""); err != nil {
			return err
		}
		return tx.EnterMergeLine(ctx, project, "b2")
	}, "c3", "a1", "b2")
}

// see SCENARIOS MG-50: the approval of a merge outlives a new entry and a passed turn, and goes with the place.
func TestMergeTurnApproval(t *testing.T) {
	s, _ := newStore(t)
	gatingTasks(t, s, "a1")
	enterLine(t, s, "a1")
	want := func(a model.MergeApproval) {
		t.Helper()
		if got := mergeTurns(t, s); len(got) != 1 || got[0].Approved != a {
			t.Errorf("MG-50: merge line = %+v, want a1 approved with %+v", got, a)
		}
	}
	want(model.MergeApproval{})
	approval := model.MergeApproval{Head: "h1", Config: "c1", Go: true}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.ApproveMergeTurn(ctx, "a1", approval) })
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.RequeueMergeTurn(ctx, "a1") })
	enterLine(t, s, "a1")
	want(approval)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "a1", model.TaskGating, "")
	})
	enterLine(t, s, "a1")
	want(model.MergeApproval{})
}

// see SCENARIOS MG-44: a refused entry or an unreadable store is an error, never a place in line.
func TestMergeLineRefusals(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "q1")
	ctx := context.Background()
	steps := []struct {
		name string
		want error
		step func(ctx context.Context, tx *Tx) error
	}{
		{"MG-44_a_task_outside_the_gate_enters_no_line", ErrNotFound,
			func(ctx context.Context, tx *Tx) error { return tx.EnterMergeLine(ctx, project, "q1") }},
		{"MG-44_an_entry_without_a_project_is_invalid", ErrInvalid,
			func(ctx context.Context, tx *Tx) error { return tx.EnterMergeLine(ctx, "", "q1") }},
		{"MG-45_a_task_outside_the_line_takes_no_turn", ErrNotFound,
			func(ctx context.Context, tx *Tx) error { return tx.TakeMergeTurn(ctx, "q1") }},
		{"MG-50_a_task_outside_the_line_records_no_approval", ErrNotFound,
			func(ctx context.Context, tx *Tx) error { return tx.ApproveMergeTurn(ctx, "q1", model.MergeApproval{}) }},
	}
	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.Transition(ctx, tc.step); !errors.Is(err, tc.want) {
				t.Errorf("error = %v, want %v", err, tc.want)
			}
		})
	}
	t.Run("MG-44_a_missing_table_fails_every_step", func(t *testing.T) {
		if _, err := s.db.ExecContext(ctx, `DROP TABLE merge_turns`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.MergeTurns(ctx); err == nil {
			t.Error("MergeTurns = nil error, want one")
		}
		for name, step := range map[string]func(ctx context.Context, tx *Tx) error{
			"enter":   func(ctx context.Context, tx *Tx) error { return tx.EnterMergeLine(ctx, project, "q1") },
			"take":    func(ctx context.Context, tx *Tx) error { return tx.TakeMergeTurn(ctx, "q1") },
			"park":    func(ctx context.Context, tx *Tx) error { return tx.ParkMergeTurn(ctx, "q1") },
			"requeue": func(ctx context.Context, tx *Tx) error { return tx.RequeueMergeTurn(ctx, "q1") },
			"approve": func(ctx context.Context, tx *Tx) error { return tx.ApproveMergeTurn(ctx, "q1", model.MergeApproval{}) },
			"sync":    func(ctx context.Context, tx *Tx) error { _, err := tx.SyncMergeTurn(ctx, "q1", "h1"); return err },
		} {
			if err := s.Transition(ctx, step); err == nil {
				t.Errorf("%s = nil error, want one", name)
			}
		}
	})
}

// see SCENARIOS MG-49
func TestMergeTurnSync(t *testing.T) {
	s, _ := newStore(t)
	gatingTasks(t, s, "a1", "b2")
	enterLine(t, s, "a1")
	for _, tc := range []struct {
		name string
		id   model.TaskID
		head string
		want bool
	}{
		{"the first catch-up discards nothing", "a1", "h1", false},
		{"a second request for the same head discards nothing", "a1", "h1", false},
		{"a catch-up of the caught-up head discards its result", "a1", "h2", true},
		{"a task outside the line records nothing", "b2", "h9", false},
	} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			got, err := tx.SyncMergeTurn(ctx, tc.id, tc.head)
			if got != tc.want {
				t.Errorf("MG-49: %s: discarded = %v, want %v", tc.name, got, tc.want)
			}
			return err
		})
	}
}
