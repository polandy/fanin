package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// see SCENARIOS SW-21
func TestWipOpenHeads(t *testing.T) {
	p := config.Project{Name: project, Path: readsDir}
	t.Run("SW-21_the_open_heads_are_the_branches_of_the_open_PRs", func(t *testing.T) {
		rd, r := readsFor(t, forge.KindGitHub, listForge{prs: []forge.PR{{HeadBranch: "wip/a1"}, {HeadBranch: ghHeadBranch}}})
		got, err := rd.forges.OpenHeads(context.Background(), p)
		if err != nil {
			t.Fatalf("OpenHeads: %v", err)
		}
		if diff := cmp.Diff([]string{"wip/a1", ghHeadBranch}, got); diff != "" {
			t.Errorf("heads (-want +got):\n%s", diff)
		}
		r.Done()
	})
	t.Run("SW-21_an_unreadable_list_is_an_error_not_an_empty_list", func(t *testing.T) {
		boom := errors.New("503")
		rd, _ := readsFor(t, forge.KindGitHub, listForge{err: boom})
		if _, err := rd.forges.OpenHeads(context.Background(), p); !errors.Is(err, boom) {
			t.Errorf("OpenHeads error = %v, want %v", err, boom)
		}
	})
}
