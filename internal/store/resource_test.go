package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const treePath = "/srv/proj-a-1-x"

func openResources(t *testing.T, s *Store) []model.Resource {
	t.Helper()
	got, err := s.OpenResources(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestResources(t *testing.T) {
	t.Run("SW-6_a_registered_resource_is_open_until_released", func(t *testing.T) {
		s, clk := newStore(t)
		ctx := context.Background()
		r := model.Resource{Kind: model.ResourceWorktree, Locator: treePath, Project: project, TaskID: "a1", RunID: "a1-r1"}
		if err := s.RegisterResource(ctx, r); err != nil {
			t.Fatal(err)
		}
		got := openResources(t, s)
		if len(got) != 1 {
			t.Fatalf("open = %+v, want one", got)
		}
		want := r
		want.ID, want.CreatedAt = got[0].ID, t0
		if diff := cmp.Diff(want, got[0]); diff != "" {
			t.Errorf("open resource (-want +got):\n%s", diff)
		}
		clk.Advance(time.Minute)
		if err := s.ReleaseResource(ctx, got[0].ID); err != nil {
			t.Fatal(err)
		}
		if got := openResources(t, s); len(got) != 0 {
			t.Errorf("open after release = %+v, want none", got)
		}
	})

	t.Run("SW-6_a_release_by_locator_closes_only_that_resource", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		for _, k := range []model.ResourceKind{model.ResourceReviewWorktree, model.ResourceRunDir} {
			if err := s.RegisterResource(ctx, model.Resource{Kind: k, Locator: treePath, Project: project}); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			if err := s.ReleaseResourceAt(ctx, model.ResourceReviewWorktree, treePath); err != nil {
				t.Fatal(err)
			}
		}
		got := openResources(t, s)
		if len(got) != 1 || got[0].Kind != model.ResourceRunDir {
			t.Errorf("open = %+v, want the run dir only", got)
		}
	})

	t.Run("SW-6_a_locator_registered_again_reopens_for_the_new_run", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		r := model.Resource{Kind: model.ResourceWorktree, Locator: treePath, Project: project, TaskID: "a1", RunID: "a1-r1"}
		if err := s.RegisterResource(ctx, r); err != nil {
			t.Fatal(err)
		}
		id := openResources(t, s)[0].ID
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.MarkResource(ctx, id, model.ResourceDirty)
			return err
		})
		if err := s.ReleaseResource(ctx, id); err != nil {
			t.Fatal(err)
		}
		r.RunID = "a1-r2"
		if err := s.RegisterResource(ctx, r); err != nil {
			t.Fatal(err)
		}
		got := openResources(t, s)
		if len(got) != 1 || got[0].ID != id || got[0].RunID != "a1-r2" || got[0].LastError != "" {
			t.Errorf("open = %+v, want row %d reopened for a1-r2 without an error", got, id)
		}
	})

	t.Run("SW-9_mark_returns_the_previous_error", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		if err := s.RegisterResource(ctx, model.Resource{Kind: model.ResourceWorktree, Locator: treePath,
			Project: project}); err != nil {
			t.Fatal(err)
		}
		id := openResources(t, s)[0].ID
		var prev []string
		for range 2 {
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				p, err := tx.MarkResource(ctx, id, model.ResourceDirty)
				prev = append(prev, p)
				return err
			})
		}
		if diff := cmp.Diff([]string{"", model.ResourceDirty}, prev); diff != "" {
			t.Errorf("previous errors (-want +got):\n%s", diff)
		}
		if err := s.ReleaseResource(ctx, id); err != nil {
			t.Fatal(err)
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.MarkResource(ctx, id, "x")
			return err
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("mark of a released resource = %v, want ErrNotFound", err)
		}
	})

	t.Run("SW-10_an_invalid_registration_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		for _, r := range []model.Resource{
			{Kind: "socket", Locator: treePath, Project: project},
			{Kind: model.ResourcePane, Project: project},
			{Kind: model.ResourcePane, Locator: "agent"},
		} {
			if err := s.RegisterResource(context.Background(), r); !errors.Is(err, ErrInvalid) {
				t.Errorf("RegisterResource(%+v) = %v, want ErrInvalid", r, err)
			}
		}
	})

	t.Run("SW-6_counts_list_the_open_resources_per_kind", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		for _, r := range []model.Resource{{Kind: model.ResourcePane, Locator: "a"},
			{Kind: model.ResourcePane, Locator: "b"}, {Kind: model.ResourceRunDir, Locator: "/runs/r1"}} {
			r.Project = project
			if err := s.RegisterResource(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.ReleaseResource(ctx, openResources(t, s)[2].ID); err != nil {
			t.Fatal(err)
		}
		got, err := s.ResourceCounts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]Count{{Project: project, Key: string(model.ResourcePane), N: 2}}, got); diff != "" {
			t.Errorf("counts (-want +got):\n%s", diff)
		}
	})

	t.Run("SW-8_an_unreadable_resource_or_store_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		r := model.Resource{Kind: model.ResourcePane, Locator: "agent", Project: project}
		if err := s.RegisterResource(ctx, r); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE resources SET kind = 'socket'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.OpenResources(ctx, project); err == nil {
			t.Error("OpenResources read an unknown kind")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if err := s.RegisterResource(ctx, r); err == nil {
			t.Error("RegisterResource on a closed store succeeded")
		}
		if err := s.ReleaseResource(ctx, 1); err == nil {
			t.Error("ReleaseResource on a closed store succeeded")
		}
		if err := s.ReleaseResourceAt(ctx, r.Kind, r.Locator); err == nil {
			t.Error("ReleaseResourceAt on a closed store succeeded")
		}
		if _, err := s.OpenResources(ctx, project); err == nil {
			t.Error("OpenResources on a closed store succeeded")
		}
	})
}
