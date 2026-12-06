package review_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// notWorktree is git's answer to a worktree remove of a directory it has not registered.
var notWorktree = testutil.Reply{ExitCode: 128, Stderr: "fatal: '.claude/worktrees/fanin-review-42' is not a working tree"}

// leftover makes the review worktree directory of PR number below a fresh clone directory, as a restart leaves it.
func leftover(t *testing.T) (dir, wt string) {
	t.Helper()
	dir = t.TempDir()
	wt = review.Worktree(dir, number)
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "stale.go"), []byte("package stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, wt
}

func TestReviewLeftoverWorktreeOC38(t *testing.T) {
	tests := []struct {
		name   string
		remove testutil.Reply
	}{
		{"OC-38_a_registered_leftover_worktree_is_removed_before_the_add", testutil.Reply{}},
		{"OC-38_an_unregistered_leftover_directory_is_removed_before_the_add", notWorktree},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir, wt := leftover(t)
			git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(git(gitFetch, "-q", gitRemote, headBranch), testutil.Reply{})
			rr.Expect(git("rev-list", "--parents", "-n", "1", headSHA), ownCommit)
			rr.Expect(git(gitWorktree, "remove", "--force", wt), tc.remove)
			rr.Expect(git(gitWorktree, "prune"), testutil.Reply{})
			rr.Expect(git(gitWorktree, "add", "-q", "--detach", wt, headSHA), testutil.Reply{})
			rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
			rr.Expect(git(gitWorktree, "remove", "--force", wt), testutil.Reply{})
			f := newForge(nil, []forge.Comment{comment(9, readyBody)})
			req := request()
			req.Dir = dir
			got, err := newSetup(rr, f).reviewer().Review(context.Background(), req)
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			rr.Done()
			if got.Verdict != review.Ready {
				t.Errorf("verdict = %s, want ready", got.Verdict)
			}
			if _, err := os.Stat(filepath.Join(wt, "stale.go")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the leftover file is still there (stat err %v)", err)
			}
			if r := headGate(t, f); r.Verdict != gate.Green {
				t.Errorf("gate = %s, want GREEN after the review", r)
			}
		})
	}
	t.Run("OC-38_a_failed_prune_is_an_error_and_posts_nothing", func(t *testing.T) {
		dir, wt := leftover(t)
		git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(git(gitFetch, "-q", gitRemote, headBranch), testutil.Reply{})
		rr.Expect(git("rev-list", "--parents", "-n", "1", headSHA), ownCommit)
		rr.Expect(git(gitWorktree, "remove", "--force", wt), testutil.Reply{})
		rr.Expect(git(gitWorktree, "prune"), testutil.Reply{ExitCode: 128, Stderr: "fatal: unable to prune"})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		req := request()
		req.Dir = dir
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), req); err == nil {
			t.Fatal("Review succeeded, want the prune error")
		}
		rr.Done()
		if len(f.posted()) != 0 {
			t.Errorf("a failed review posted %+v", f.posted())
		}
	})
}

func TestSweepOC38(t *testing.T) {
	t.Run("OC-38_start_removes_every_fanin_review_worktree_and_prunes", func(t *testing.T) {
		dir, wt := leftover(t)
		other := review.Worktree(dir, 7)
		keep := filepath.Join(dir, ".claude", "worktrees", "fanin-446-other")
		for _, d := range []string{other, keep} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(git(gitWorktree, "remove", "--force", wt), testutil.Reply{})
		rr.Expect(git(gitWorktree, "remove", "--force", other), notWorktree)
		rr.Expect(git(gitWorktree, "prune"), testutil.Reply{})
		if err := review.Sweep(context.Background(), rr, dir); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
		rr.Done()
		var left []string
		entries, err := os.ReadDir(filepath.Join(dir, ".claude", "worktrees"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			left = append(left, e.Name())
		}
		if diff := cmp.Diff([]string{"fanin-446-other"}, left); diff != "" {
			t.Errorf("worktrees left (-want +got):\n%s", diff)
		}
	})
	t.Run("OC-38_no_worktree_directory_only_prunes", func(t *testing.T) {
		dir := t.TempDir()
		rr := testutil.NewRecordingRunner(t)
		rr.Expect([]string{gitBin, "-C", dir, gitWorktree, "prune"}, testutil.Reply{})
		if err := review.Sweep(context.Background(), rr, dir); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
		rr.Done()
	})
	t.Run("OC-38_a_failed_prune_is_an_error", func(t *testing.T) {
		dir := t.TempDir()
		rr := testutil.NewRecordingRunner(t)
		rr.Expect([]string{gitBin, "-C", dir, gitWorktree, "prune"}, testutil.Reply{ExitCode: 128})
		if err := review.Sweep(context.Background(), rr, dir); err == nil {
			t.Fatal("Sweep succeeded, want the prune error")
		}
		rr.Done()
	})
}

// see SCENARIOS RP-22
func TestClearWorktreeRP22(t *testing.T) {
	t.Run("RP-22_the_worktree_of_a_cut_review_is_removed_and_pruned", func(t *testing.T) {
		dir, wt := leftover(t)
		git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(git(gitWorktree, "remove", "--force", wt), testutil.Reply{})
		rr.Expect(git(gitWorktree, "prune"), testutil.Reply{})
		if err := review.ClearWorktree(context.Background(), rr, dir, number); err != nil {
			t.Fatalf("ClearWorktree: %v", err)
		}
		rr.Done()
		if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the worktree is still there (stat err %v)", err)
		}
	})
	t.Run("RP-22_no_worktree_runs_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		if err := review.ClearWorktree(context.Background(), rr, t.TempDir(), number); err != nil {
			t.Fatalf("ClearWorktree: %v", err)
		}
		rr.Done()
	})
	t.Run("RP-22_a_failed_prune_is_an_error", func(t *testing.T) {
		dir, wt := leftover(t)
		git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(git(gitWorktree, "remove", "--force", wt), testutil.Reply{})
		rr.Expect(git(gitWorktree, "prune"), testutil.Reply{ExitCode: 128})
		if err := review.ClearWorktree(context.Background(), rr, dir, number); err == nil {
			t.Fatal("ClearWorktree succeeded, want the prune error")
		}
		rr.Done()
	})
}
