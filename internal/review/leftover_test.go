package review_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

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

// removeAll deletes the directory like the reaper's removal of a review worktree does.
func removeAll(t *testing.T) func(string) {
	return func(wt string) {
		if err := os.RemoveAll(wt); err != nil {
			t.Error(err)
		}
	}
}

func TestReviewLeftoverWorktreeOC38(t *testing.T) {
	t.Run("OC-38_a_registered_leftover_is_released_through_the_reaper_before_the_add", func(t *testing.T) {
		dir, wt := leftover(t)
		git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(git(gitFetch, "-q", gitRemote, baseBranch, headBranch), testutil.Reply{})
		rr.Expect(git("rev-list", "--parents", "-n", "1", headSHA), ownCommit)
		rr.Expect(git(gitWorktree, "add", "-q", "--detach", wt, headSHA), testutil.Reply{})
		rr.Expect(git("log", "--reverse", "--first-parent", "--diff-merges=off", "--name-only", "--format=\x1e%H", "origin/main.."+headSHA), testFirstLog)
		rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
		rr.Expect(git(gitWorktree, gitRemove, "--force", wt), testutil.Reply{})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		req := request()
		req.Dir = dir
		s := newSetup(rr, f)
		s.events.removeFn = removeAll(t)
		got, err := s.reviewer().Review(context.Background(), req)
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		if got.Verdict != review.Ready {
			t.Errorf("verdict = %s, want ready", got.Verdict)
		}
		if diff := cmp.Diff([]string{wt}, s.events.removed); diff != "" {
			t.Errorf("removed (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{callRemove, callRegister}, s.events.calls); diff != "" {
			t.Errorf("the leftover goes before the registration (-want +got):\n%s", diff)
		}
		if r := headGate(t, f); r.Verdict != gate.Green {
			t.Errorf("gate = %s, want GREEN after the review", r)
		}
	})
	t.Run("OC-38_no_leftover_asks_the_reaper_for_nothing", func(t *testing.T) {
		dir := t.TempDir()
		git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
		wt := review.Worktree(dir, number)
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(git(gitFetch, "-q", gitRemote, baseBranch, headBranch), testutil.Reply{})
		rr.Expect(git("rev-list", "--parents", "-n", "1", headSHA), ownCommit)
		rr.Expect(git(gitWorktree, "add", "-q", "--detach", wt, headSHA), testutil.Reply{})
		rr.Expect(git("log", "--reverse", "--first-parent", "--diff-merges=off", "--name-only", "--format=\x1e%H", "origin/main.."+headSHA), testFirstLog)
		rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
		rr.Expect(git(gitWorktree, gitRemove, "--force", wt), testutil.Reply{})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		req := request()
		req.Dir = dir
		s := newSetup(rr, f)
		if _, err := s.reviewer().Review(context.Background(), req); err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		if len(s.events.removed) != 0 {
			t.Errorf("removed = %v, want none", s.events.removed)
		}
	})
	t.Run("OC-38_an_unregistered_leftover_stops_the_add_with_the_fix_named", func(t *testing.T) {
		dir, wt := leftover(t)
		git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(git(gitFetch, "-q", gitRemote, baseBranch, headBranch), testutil.Reply{})
		rr.Expect(git("rev-list", "--parents", "-n", "1", headSHA), ownCommit)
		rr.Expect(git(gitWorktree, "add", "-q", "--detach", wt, headSHA),
			testutil.Reply{ExitCode: 128, Stderr: "fatal: already exists"})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		req := request()
		req.Dir = dir
		_, err := newSetup(rr, f).reviewer().Review(context.Background(), req)
		if err == nil || !strings.Contains(err.Error(), "worktree remove --force "+wt) {
			t.Fatalf("Review = %v, want the error naming git worktree remove --force %s", err, wt)
		}
		rr.Done()
		if len(f.posted()) != 0 {
			t.Errorf("a failed review posted %+v", f.posted())
		}
	})
	t.Run("OC-38_a_failed_release_is_an_error_and_posts_nothing", func(t *testing.T) {
		dir, _ := leftover(t)
		git := func(args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(git(gitFetch, "-q", gitRemote, baseBranch, headBranch), testutil.Reply{})
		rr.Expect(git("rev-list", "--parents", "-n", "1", headSHA), ownCommit)
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		req := request()
		req.Dir = dir
		s := newSetup(rr, f)
		s.events.removeErr = errors.New("unable to prune")
		if _, err := s.reviewer().Review(context.Background(), req); !errors.Is(err, s.events.removeErr) {
			t.Fatalf("Review = %v, want the release error", err)
		}
		rr.Done()
		if len(f.posted()) != 0 {
			t.Errorf("a failed review posted %+v", f.posted())
		}
		if len(s.events.registered) != 0 {
			t.Errorf("registered = %v, want none before the leftover is gone", s.events.registered)
		}
	})
}
