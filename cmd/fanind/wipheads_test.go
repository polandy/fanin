package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const wipA1 = "wip/a1"

// see SCENARIOS SW-21
func TestWipHeads(t *testing.T) {
	p := config.Project{Name: project, Path: readsDir}
	argv := []string{gitProgram, "-C", readsDir, "ls-remote", "--heads", gitOrigin, "refs/heads/wip/*"}
	read := func(t *testing.T, reply testutil.Reply) ([]string, error) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(argv, reply)
		got, err := (&forges{runner: r}).WipHeads(context.Background(), p)
		r.Done()
		return got, err
	}
	t.Run("SW-21_the_wip_heads_are_the_wip_branches_on_origin", func(t *testing.T) {
		got, err := read(t, testutil.Reply{Stdout: "abc\trefs/heads/wip/a1\ndef\trefs/heads/wip/a2\n"})
		if err != nil {
			t.Fatalf("WipHeads: %v", err)
		}
		if diff := cmp.Diff([]string{wipA1, "wip/a2"}, got); diff != "" {
			t.Errorf("heads (-want +got):\n%s", diff)
		}
	})
	t.Run("SW-21_a_failed_listing_is_an_error", func(t *testing.T) {
		boom := errors.New("offline")
		if _, err := read(t, testutil.Reply{Err: boom}); !errors.Is(err, boom) {
			t.Errorf("WipHeads error = %v, want %v", err, boom)
		}
	})
	t.Run("SW-21_an_unreadable_line_is_an_error", func(t *testing.T) {
		if _, err := read(t, testutil.Reply{Stdout: "garbage\n"}); !errors.Is(err, errWipList) {
			t.Errorf("WipHeads error = %v, want %v", err, errWipList)
		}
	})
}

// see SCENARIOS SW-21
func TestWipOpenHeads(t *testing.T) {
	p := config.Project{Name: project, Path: readsDir}
	t.Run("SW-21_the_open_heads_are_the_branches_of_the_open_PRs", func(t *testing.T) {
		rd, r := readsFor(t, forge.KindGitHub, listForge{prs: []forge.PR{{HeadBranch: wipA1}, {HeadBranch: ghHeadBranch}}})
		got, err := rd.forges.OpenHeads(context.Background(), p)
		if err != nil {
			t.Fatalf("OpenHeads: %v", err)
		}
		if diff := cmp.Diff([]string{wipA1, ghHeadBranch}, got); diff != "" {
			t.Errorf("heads (-want +got):\n%s", diff)
		}
		r.Done()
	})
	t.Run("SW-21_a_list_at_the_limit_may_be_cut_off_and_is_an_error", func(t *testing.T) {
		rd, _ := readsFor(t, forge.KindGitHub, listForge{prs: make([]forge.PR, github.ListLimit)})
		if _, err := rd.forges.OpenHeads(context.Background(), p); !errors.Is(err, errWipList) {
			t.Errorf("OpenHeads error = %v, want %v", err, errWipList)
		}
	})
	t.Run("SW-21_an_unreadable_list_is_an_error_not_an_empty_list", func(t *testing.T) {
		boom := errors.New("503")
		rd, _ := readsFor(t, forge.KindGitHub, listForge{err: boom})
		if _, err := rd.forges.OpenHeads(context.Background(), p); !errors.Is(err, boom) {
			t.Errorf("OpenHeads error = %v, want %v", err, boom)
		}
	})
}
