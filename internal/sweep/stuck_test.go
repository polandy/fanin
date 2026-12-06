package sweep

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// failingSource fails every read.
type failingSource struct{ err error }

func (f failingSource) OpenResources(context.Context, string) ([]model.Resource, error) {
	return nil, f.err
}

var start = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// testProject is the project the sweep tests use.
const testProject = "alpha"

const (
	stuckProject = testProject
	stuckTree    = "/srv/alpha-fix"
)

func register(t *testing.T, st *store.Store, kind model.ResourceKind, locator string) {
	t.Helper()
	if err := st.RegisterResource(t.Context(), model.Resource{Kind: kind, Locator: locator, Project: stuckProject,
		TaskID: "a1"}); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS SW-14
func TestStuck(t *testing.T) {
	t.Run("SW-14_lists_only_the_open_resources_that_carry_a_last_error", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(start))
		register(t, st, model.ResourceWorktree, stuckTree)
		register(t, st, model.ResourceLocalBranch, "/srv/alpha:fix/x")
		register(t, st, model.ResourceRunDir, "/runs/a1-1")
		open, err := st.OpenResources(t.Context(), stuckProject)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.MarkResource(ctx, open[0].ID, "unable to prune")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.ReleaseResource(t.Context(), open[2].ID); err != nil {
			t.Fatal(err)
		}
		got, err := Stuck(t.Context(), st, []string{stuckProject})
		if err != nil {
			t.Fatalf("Stuck: %v", err)
		}
		if len(got) != 1 || got[0].Locator != stuckTree || got[0].LastError != "unable to prune" {
			t.Errorf("stuck = %+v, want the worktree with its error", got)
		}
	})
	t.Run("SW-14_nothing_failed_is_an_empty_list", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(start))
		register(t, st, model.ResourceWorktree, stuckTree)
		got, err := Stuck(t.Context(), st, []string{stuckProject})
		if err != nil || len(got) != 0 {
			t.Errorf("Stuck = %v, %v, want none", got, err)
		}
	})
	t.Run("SW-14_an_unreadable_store_is_an_error_not_an_empty_list", func(t *testing.T) {
		boom := errors.New("boom")
		_, err := Stuck(t.Context(), failingSource{boom}, []string{stuckProject})
		if !errors.Is(err, boom) {
			t.Errorf("Stuck = %v, want the read error", err)
		}
	})
}
