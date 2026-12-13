package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

type reapStep struct {
	argv  []string
	reply testutil.Reply
}

func runReap(t *testing.T, script []reapStep, call func(*Maker) error, wantErr error) {
	t.Helper()
	r := testutil.NewRecordingRunner(t)
	for _, s := range script {
		r.Expect(s.argv, s.reply)
	}
	err := call(New(r))
	if wantErr == nil && err != nil {
		t.Errorf("err = %v, want nil", err)
	}
	if wantErr != nil && !errors.Is(err, wantErr) {
		t.Errorf("err = %v, want %v", err, wantErr)
	}
	r.Done()
}

func TestRemove(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	const old = "/srv/alpha-old"
	list := git("worktree", "list", "--porcelain")
	listed := testutil.Reply{Stdout: listing([2]string{old, branch})}
	status := []string{gitProgram, "-C", old, "status", "--porcelain"}
	unpushed := []string{gitProgram, "-C", old, "rev-list", "--max-count=1", "HEAD", "--not", "--remotes"}
	remove := git("worktree", "remove", old)
	ok := testutil.Reply{}
	tests := []struct {
		name    string
		script  []reapStep
		wantErr error
	}{
		{name: "SW-6_a_clean_pushed_worktree_is_removed",
			script: []reapStep{{list, listed}, {status, ok}, {unpushed, ok}, {remove, ok}}},
		{name: "SW-6_a_worktree_git_no_longer_lists_is_gone",
			script: []reapStep{{list, testutil.Reply{Stdout: listing()}}}},
		{name: "SW-9_a_dirty_worktree_stays",
			script:  []reapStep{{list, listed}, {status, testutil.Reply{Stdout: "?? notes.txt\n"}}},
			wantErr: ErrDirty},
		{name: "SW-8_an_unpushed_commit_stays",
			script:  []reapStep{{list, listed}, {status, ok}, {unpushed, testutil.Reply{Stdout: "abc123\n"}}},
			wantErr: ErrUnpushed},
		{name: "SW-8_an_unreadable_listing_is_an_error",
			script:  []reapStep{{list, testutil.Reply{ExitCode: 128, Stderr: "fatal: not a git repository"}}},
			wantErr: ErrGit},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runReap(t, tc.script, func(m *Maker) error { return m.Remove(t.Context(), p, old) }, tc.wantErr)
		})
	}
}

func TestRemoveDetached(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	const wt = repoPath + "/.fanin-review/pr-7"
	list := git("worktree", "list", "--porcelain")
	prune := git("worktree", "prune")
	ok := testutil.Reply{}
	tests := []struct {
		name    string
		script  []reapStep
		wantErr error
	}{
		{name: "SW-6_a_review_worktree_is_force_removed",
			script: []reapStep{{list, testutil.Reply{Stdout: "worktree " + wt + "\nHEAD ccc\ndetached\n\n"}},
				{git("worktree", "remove", "--force", wt), ok}, {prune, ok}}},
		{name: "SW-6_a_gone_review_worktree_is_only_pruned",
			script: []reapStep{{list, testutil.Reply{Stdout: listing()}}, {prune, ok}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runReap(t, tc.script, func(m *Maker) error { return m.RemoveDetached(t.Context(), p, wt) }, tc.wantErr)
		})
	}
}

func TestRemoveDetachedBareDirectory(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, "stale.go"), []byte("package stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("OC-38_a_directory_git_does_not_list_is_deleted", func(t *testing.T) {
		runReap(t, []reapStep{{git("worktree", "list", "--porcelain"), testutil.Reply{Stdout: listing()}},
			{git("worktree", "prune"), testutil.Reply{}}},
			func(m *Maker) error { return m.RemoveDetached(t.Context(), p, wt) }, nil)
		if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory is still there (stat err %v)", err)
		}
	})
}

func TestDeleteBranch(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	show := git("show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	unpushed := git("rev-list", "--max-count=1", "refs/heads/"+branch, "--not", "--remotes")
	del := git("branch", "-D", branch)
	ok := testutil.Reply{}
	tests := []struct {
		name    string
		script  []reapStep
		wantErr error
	}{
		{name: "SW-6_a_pushed_branch_is_deleted", script: []reapStep{{show, ok}, {unpushed, ok}, {del, ok}}},
		{name: "SW-6_a_missing_branch_is_gone", script: []reapStep{{show, testutil.Reply{ExitCode: 1}}}},
		{name: "SW-8_an_unpushed_branch_stays",
			script:  []reapStep{{show, ok}, {unpushed, testutil.Reply{Stdout: "abc123\n"}}},
			wantErr: ErrUnpushed},
		{name: "SW-8_a_refused_delete_is_an_error",
			script:  []reapStep{{show, ok}, {unpushed, ok}, {del, testutil.Reply{ExitCode: 1, Stderr: "checked out"}}},
			wantErr: ErrGit},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runReap(t, tc.script, func(m *Maker) error { return m.DeleteBranch(t.Context(), p, branch) }, tc.wantErr)
		})
	}
}

// leftoverDir makes a directory with a file in it, in a parent the test may lock.
func leftoverDir(t *testing.T) (parent, dir string) {
	t.Helper()
	parent = t.TempDir()
	dir = filepath.Join(parent, "alpha-left")
	if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "x.js"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return parent, dir
}

// lockParent makes the parent read-only, so its children cannot be deleted; a root user is not stopped by it.
func lockParent(t *testing.T, parent string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root deletes through a read-only parent")
	}
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
}

func TestRemoveLeftover(t *testing.T) {
	p := config.Project{Name: project, Path: repoPath, Base: baseBranch}
	list := git("worktree", "list", "--porcelain")
	prune := git("worktree", "prune")
	ok := testutil.Reply{}
	t.Run("SW-17_an_undeletable_leftover_is_an_error_naming_the_path", func(t *testing.T) {
		parent, dir := leftoverDir(t)
		lockParent(t, parent)
		r := testutil.NewRecordingRunner(t)
		r.Expect(list, testutil.Reply{Stdout: listing()})
		err := New(r).Remove(t.Context(), p, dir)
		if !errors.Is(err, ErrLeftover) || !strings.Contains(err.Error(), dir) {
			t.Errorf("err = %v, want ErrLeftover naming %s", err, dir)
		}
		r.Done()
	})
	t.Run("SW-17_an_undeletable_review_leftover_is_an_error", func(t *testing.T) {
		parent, dir := leftoverDir(t)
		lockParent(t, parent)
		r := testutil.NewRecordingRunner(t)
		r.Expect(list, testutil.Reply{Stdout: listing()})
		r.Expect(prune, ok)
		if err := New(r).RemoveDetached(t.Context(), p, dir); !errors.Is(err, ErrLeftover) {
			t.Errorf("err = %v, want ErrLeftover", err)
		}
		r.Done()
	})
	t.Run("SW-17_an_unlisted_leftover_is_deleted", func(t *testing.T) {
		_, dir := leftoverDir(t)
		runReap(t, []reapStep{{list, testutil.Reply{Stdout: listing()}}},
			func(m *Maker) error { return m.Remove(t.Context(), p, dir) }, nil)
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory is still there (stat err %v)", err)
		}
	})
	t.Run("SW-17_a_directory_git_could_not_delete_is_deleted_after_it_unregistered", func(t *testing.T) {
		_, dir := leftoverDir(t)
		status := []string{gitProgram, "-C", dir, "status", "--porcelain"}
		unpushed := []string{gitProgram, "-C", dir, "rev-list", "--max-count=1", "HEAD", "--not", "--remotes"}
		runReap(t, []reapStep{{list, testutil.Reply{Stdout: listing([2]string{dir, branch})}}, {status, ok}, {unpushed, ok},
			{git("worktree", "remove", dir), testutil.Reply{ExitCode: 255, Stderr: "failed to delete: Permission denied"}},
			{list, testutil.Reply{Stdout: listing()}}},
			func(m *Maker) error { return m.Remove(t.Context(), p, dir) }, nil)
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory is still there (stat err %v)", err)
		}
	})
	t.Run("SW-17_a_refused_remove_that_stays_registered_is_the_git_error", func(t *testing.T) {
		_, dir := leftoverDir(t)
		status := []string{gitProgram, "-C", dir, "status", "--porcelain"}
		unpushed := []string{gitProgram, "-C", dir, "rev-list", "--max-count=1", "HEAD", "--not", "--remotes"}
		listed := testutil.Reply{Stdout: listing([2]string{dir, branch})}
		runReap(t, []reapStep{{list, listed}, {status, ok}, {unpushed, ok},
			{git("worktree", "remove", dir), testutil.Reply{ExitCode: 128, Stderr: "locked"}}, {list, listed}},
			func(m *Maker) error { return m.Remove(t.Context(), p, dir) }, ErrGit)
	})
}
