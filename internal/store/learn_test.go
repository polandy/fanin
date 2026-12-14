package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

func readLearn(t *testing.T, s *Store, p string) []model.LearnEntry {
	t.Helper()
	list, err := s.LearnEntries(context.Background(), p)
	if err != nil {
		t.Fatalf("LearnEntries: %v", err)
	}
	return list
}

// see SCENARIOS RC-7, RC-9, RC-13, RC-14
func TestLearnEntries(t *testing.T) {
	merged := t0.Add(-time.Hour)
	first := model.LearnEntry{Project: project, Cause: model.RedLint, Rule: "Wrap errors with %w.", Check: "make lint",
		TaskID: "t-1", PR: 7, MergedAt: merged}
	t.Run("RC-7_an_entry_keeps_its_fields_and_provenance_with_one_hit", func(t *testing.T) {
		s, _ := newStore(t)
		var id int64
		mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
			id, err = tx.AddLearnEntry(ctx, first)
			if err != nil {
				return err
			}
			_, err = tx.AddLearnEntry(ctx, model.LearnEntry{Project: projectB, Cause: model.RedTest, Rule: "r",
				TaskID: "t-2", PR: 8, MergedAt: merged})
			return err
		})
		want := first
		want.ID, want.Hits, want.LastHit = id, 1, t0
		if diff := cmp.Diff([]model.LearnEntry{want}, readLearn(t, s, project)); diff != "" {
			t.Errorf("entries (-want +got):\n%s", diff)
		}
		if got := len(readLearn(t, s, "")); got != 2 {
			t.Errorf("entries of every project = %d, want 2", got)
		}
	})
	t.Run("RC-9_strengthen_counts_a_hit_and_fills_only_empty_fields", func(t *testing.T) {
		s, clk := newStore(t)
		var id int64
		mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
			id, err = tx.AddLearnEntry(ctx, first)
			return err
		})
		clk.Advance(time.Hour)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.StrengthenLearnEntry(ctx, project, id, model.LearnEntry{Why: "errorlint", Check: "make vet",
				TaskID: "t-9", PR: 99})
		})
		got := readLearn(t, s, project)[0]
		if got.Hits != 2 || got.Why != "errorlint" || got.Check != "make lint" || got.PR != 7 || got.TaskID != "t-1" ||
			!got.LastHit.Equal(t0.Add(time.Hour)) {
			t.Errorf("strengthened = %+v; want 2 hits, why filled, check and provenance kept, last hit now", got)
		}
	})
	t.Run("RC-13_delete_removes_an_entry_and_an_unknown_one_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		var id int64
		mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
			id, err = tx.AddLearnEntry(ctx, first)
			return err
		})
		ctx := context.Background()
		if err := s.DeleteLearnEntry(ctx, projectB, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("delete in another project = %v, want ErrNotFound", err)
		}
		if err := s.DeleteLearnEntry(ctx, project, id); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if got := readLearn(t, s, project); len(got) != 0 {
			t.Errorf("entries after delete = %+v, want none", got)
		}
		if err := s.DeleteLearnEntry(ctx, project, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("delete again = %v, want ErrNotFound", err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.StrengthenLearnEntry(ctx, project, id, first); !errors.Is(err, ErrNotFound) {
				t.Errorf("strengthen a deleted entry = %v, want ErrNotFound", err)
			}
			return nil
		})
	})
	t.Run("RC-14_counts_add_up_per_project_and_outcome", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, c := range []struct {
				p string
				o model.LearnOutcome
				n int
			}{{project, model.LearnAdded, 2}, {project, model.LearnAdded, 1}, {project, model.LearnRejected, 1},
				{project, model.LearnEvicted, 0}, {projectB, model.LearnMalformed, 4}} {
				if err := tx.CountLearn(ctx, c.p, c.o, c.n); err != nil {
					return err
				}
			}
			return nil
		})
		got, err := s.LearnCounts(context.Background(), "")
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]model.LearnCounts{project: {model.LearnAdded: 3, model.LearnRejected: 1},
			projectB: {model.LearnMalformed: 4}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("counts (-want +got):\n%s", diff)
		}
		one, err := s.LearnCounts(context.Background(), projectB)
		if err != nil || len(one) != 1 {
			t.Errorf("counts of %s = %v, %v; want that project only", projectB, one, err)
		}
	})
}

// see SCENARIOS RC-7: a closed store is an error, never an empty memory.
func TestLearnEntriesClosedStore(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.LearnEntries(ctx, project); err == nil {
		t.Error("LearnEntries on a closed store = nil error")
	}
	if _, err := s.LearnCounts(ctx, project); err == nil {
		t.Error("LearnCounts on a closed store = nil error")
	}
	if err := s.DeleteLearnEntry(ctx, project, 1); err == nil {
		t.Error("DeleteLearnEntry on a closed store = nil error")
	}
}

// see SCENARIOS RC-7, RC-14: a lessons table that cannot be written or read is an error from every call.
func TestLearnEntriesBrokenTables(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	for _, table := range []string{"learn_entries", "learn_counts"} {
		if _, err := s.db.ExecContext(ctx, `DROP TABLE `+table); err != nil {
			t.Fatal(err)
		}
	}
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if _, err := tx.LearnEntries(ctx, project); err == nil {
			t.Error("Tx.LearnEntries = nil error")
		}
		if _, err := tx.AddLearnEntry(ctx, model.LearnEntry{Project: project, Rule: "r"}); err == nil {
			t.Error("AddLearnEntry = nil error")
		}
		if err := tx.StrengthenLearnEntry(ctx, project, 1, model.LearnEntry{}); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("StrengthenLearnEntry = %v, want a store error", err)
		}
		if err := tx.CountLearn(ctx, project, model.LearnAdded, 1); err == nil {
			t.Error("CountLearn = nil error")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LearnCounts(ctx, project); err == nil {
		t.Error("LearnCounts = nil error")
	}
}
