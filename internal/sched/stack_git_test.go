//go:build integration && linux

package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

const (
	stackShared = "shared.txt"
	stackOn     = "feat/1-first"
	stackBranch = "feat/2-second"
)

// stackRepo is an origin with a clone and a worktree on stackBranch that builds on stackOn.
type stackRepo struct {
	t                   *testing.T
	origin, clone, tree string
	p                   config.Project
	g                   GitBranchWork
	// synced is stackOn's head the worktree branched from.
	synced string
}

func (r *stackRepo) git(dir string, args ...string) string {
	r.t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{Timeout: runtime.GitTimeout,
		Argv: append([]string{gitBin, "-C", dir}, args...)})
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSpace(string(res.Stdout))
}

func (r *stackRepo) commit(dir, file, text, subject string) string {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git(dir, "add", "-A")
	r.git(dir, "commit", "-q", "-m", subject)
	return r.git(dir, "rev-parse", "HEAD")
}

const tenLines = "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"

func newStackRepo(t *testing.T) *stackRepo {
	t.Helper()
	dir := t.TempDir()
	r := &stackRepo{t: t, origin: filepath.Join(dir, "origin.git"), clone: filepath.Join(dir, "clone"),
		tree: filepath.Join(dir, "second"), g: GitBranchWork{Runner: exec.Runner{}}}
	r.p = config.Project{Name: projAlpha, Path: r.clone, Base: baseMain}
	r.git(dir, "init", "-q", "--bare", "-b", baseMain, r.origin)
	r.git(dir, "clone", "-q", r.origin, r.clone)
	r.git(r.clone, "config", "user.name", "t")
	r.git(r.clone, "config", "user.email", "t@t")
	r.git(r.clone, "checkout", "-q", "-B", baseMain)
	r.commit(r.clone, stackShared, tenLines, "chore: init")
	r.git(r.clone, "push", "-q", "origin", baseMain)
	r.git(r.clone, "checkout", "-q", "-b", stackOn)
	r.synced = r.commit(r.clone, stackShared, strings.Replace(tenLines, "1\n", "first\n", 1), "feat: first")
	r.git(r.clone, "push", "-q", "origin", stackOn)
	r.git(r.clone, "worktree", "add", "-q", "-b", stackBranch, r.tree, r.synced)
	return r
}

// squash merges stackOn into the base as one commit, as the forge does, and deletes the branch.
func (r *stackRepo) squash() {
	r.t.Helper()
	r.git(r.clone, "checkout", "-q", baseMain)
	r.git(r.clone, "merge", "-q", "--squash", stackOn)
	r.git(r.clone, "commit", "-q", "-m", "feat: first (#1)")
	r.git(r.clone, "push", "-q", "origin", baseMain, ":"+stackOn)
}

func (r *stackRepo) replay() (ReplayResult, error) {
	return r.g.Replay(r.t.Context(), r.p, ReplayRequest{Tree: r.tree, Branch: stackBranch, Synced: r.synced, Head: r.synced})
}

// see SCENARIOS CH-85, CH-86
func TestStackReplayGit(t *testing.T) {
	secondText := strings.Replace(strings.Replace(tenLines, "1\n", "first second\n", 1), "9\n", "nine\n", 1)

	t.Run("CH-85_the_squash_merge_replays_without_a_conflict_in_the_same_line", func(t *testing.T) {
		r := newStackRepo(t)
		r.commit(r.tree, "a_test.txt", "t\n", "test: second")
		r.commit(r.tree, stackShared, secondText, "feat: second")
		r.git(r.tree, "push", "-q", "origin", stackBranch)
		r.squash()
		res, err := r.replay()
		if err != nil || len(res.Conflicts) > 0 || len(res.Dirty) > 0 {
			t.Fatalf("Replay = %+v, %v, want a clean one", res, err)
		}
		if got := r.git(r.tree, "log", "--format=%s", "origin/"+baseMain+"..HEAD"); got != "feat: second\ntest: second" {
			t.Errorf("commits past the base = %q, want only the stacked task's own two", got)
		}
		if got := r.git(r.origin, "rev-parse", stackBranch); got != res.Head {
			t.Errorf("origin's %s = %s, want the replayed head %s", stackBranch, got, res.Head)
		}
		if got := r.git(r.tree, "show", "HEAD:"+stackShared); got+"\n" != secondText {
			t.Errorf("%s = %q, want both changes", stackShared, got)
		}
		if _, err := os.Stat(r.tree + replaySuffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the throwaway worktree is still there: %v", err)
		}
	})

	t.Run("CH-85_a_replay_cut_off_before_its_push_is_finished", func(t *testing.T) {
		r := newStackRepo(t)
		r.commit(r.tree, stackShared, secondText, "feat: second")
		r.git(r.tree, "push", "-q", "origin", stackBranch)
		old := r.git(r.tree, "rev-parse", "HEAD")
		r.squash()
		first, err := r.replay()
		if err != nil {
			t.Fatal(err)
		}
		r.git(r.tree, "push", "-q", "--force-with-lease", "origin", old+":refs/heads/"+stackBranch)
		again, err := r.replay()
		if err != nil || again.Head != first.Head {
			t.Fatalf("Replay = %+v, %v, want head %s", again, err, first.Head)
		}
		if got := r.git(r.origin, "rev-parse", stackBranch); got != first.Head {
			t.Errorf("origin's %s = %s, want %s", stackBranch, got, first.Head)
		}
	})

	t.Run("CH-86_a_conflict_names_the_files_and_moves_nothing", func(t *testing.T) {
		r := newStackRepo(t)
		head := r.commit(r.tree, stackShared, secondText, "feat: second")
		r.squash()
		r.commit(r.clone, stackShared, strings.Replace(tenLines, "9\n", "other\n", 1), "fix: other")
		r.git(r.clone, "push", "-q", "origin", baseMain)
		res, err := r.replay()
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{stackShared}, res.Conflicts); diff != "" {
			t.Errorf("conflicts (-want +got):\n%s", diff)
		}
		if got := r.git(r.tree, "rev-parse", "HEAD"); got != head {
			t.Errorf("HEAD = %s, want it unmoved at %s", got, head)
		}
	})

	t.Run("CH-85_uncommitted_work_is_left_to_the_worker", func(t *testing.T) {
		r := newStackRepo(t)
		if err := os.WriteFile(filepath.Join(r.tree, stackShared), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.squash()
		res, err := r.replay()
		if diff := cmp.Diff([]string{stackShared}, res.Dirty); err != nil || diff != "" {
			t.Errorf("dirty (err %v, -want +got):\n%s", err, diff)
		}
	})

	t.Run("CH-85_foreign_commits_on_origin_are_never_overwritten", func(t *testing.T) {
		r := newStackRepo(t)
		r.commit(r.tree, stackShared, secondText, "feat: second")
		r.git(r.clone, "checkout", "-q", "--detach", stackOn)
		foreign := r.commit(r.clone, "foreign.txt", "x\n", "feat: foreign")
		r.git(r.clone, "push", "-q", "origin", "HEAD:refs/heads/"+stackBranch)
		r.squash()
		if _, err := r.replay(); !errors.Is(err, ErrStackPush) {
			t.Errorf("Replay = %v, want ErrStackPush", err)
		}
		if got := r.git(r.origin, "rev-parse", stackBranch); got != foreign {
			t.Errorf("origin's %s = %s, want %s", stackBranch, got, foreign)
		}
	})
}

// see SCENARIOS CH-80, CH-81
func TestStackDiffGit(t *testing.T) {
	r := newStackRepo(t)
	if err := os.WriteFile(filepath.Join(r.tree, "new.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	next := r.commit(r.clone, "other.txt", "x\n", "fix: other file")
	r.git(r.clone, "push", "-q", "origin", stackOn)
	t.Run("CH-81_a_move_and_the_uncommitted_files_are_read", func(t *testing.T) {
		got, err := r.g.StackDiff(t.Context(), r.tree, stackOn, r.synced, next)
		want := StackDiff{Moved: []string{"other.txt"}, Touched: []string{"new.txt"}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("StackDiff (err %v, -want +got):\n%s", err, diff)
		}
	})
	t.Run("CH-80_a_merged_head_is_contained", func(t *testing.T) {
		r.git(r.tree, "merge", "-q", "--no-edit", "origin/"+stackOn)
		got, err := r.g.StackDiff(t.Context(), r.tree, stackOn, r.synced, next)
		if err != nil || !got.Contained {
			t.Errorf("StackDiff = %+v, %v, want it contained", got, err)
		}
	})
	t.Run("CH-78_the_files_of_the_predecessor_are_listed", func(t *testing.T) {
		got, err := r.g.StackFiles(t.Context(), r.p, r.tree, r.synced)
		if diff := cmp.Diff([]string{stackShared}, got); err != nil || diff != "" {
			t.Errorf("StackFiles (err %v, -want +got):\n%s", err, diff)
		}
	})
	t.Run("CH-82_an_unknown_head_is_an_error", func(t *testing.T) {
		if _, err := r.g.StackDiff(t.Context(), r.tree, stackOn, r.synced, strings.Repeat("0", 40)); err == nil {
			t.Error("StackDiff = nil, want an error")
		}
	})
}
