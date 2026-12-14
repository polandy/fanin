//go:build integration && linux

package worktree_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/worktree"
)

func realGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv:    append([]string{"git", "-c", "user.name=t", "-c", "user.email=t@t", "-C", dir}, args...),
		Timeout: runtime.GitTimeout})
	if err != nil {
		t.Fatal(err)
	}
	return string(res.Stdout)
}

// see SCENARIOS SP-35: a branch checked out at another path is held; a clean such worktree is adoptable, a dirty one not.
func TestAdoptRealGitSP35(t *testing.T) {
	const branch = "feat/7-moved"
	for _, dirty := range []bool{false, true} {
		name := "SP-35_clean_worktree_at_another_path_is_adoptable"
		if dirty {
			name = "SP-35_dirty_worktree_at_another_path_is_refused"
		}
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			realGit(t, repo, "init", "-q", "-b", "main")
			realGit(t, repo, "commit", "-q", "--allow-empty", "-m", "i")
			moved := filepath.Join(t.TempDir(), "alpha-7-moved")
			realGit(t, repo, "worktree", "add", "-q", "-b", branch, moved)
			if dirty {
				if err := os.WriteFile(filepath.Join(moved, "x.txt"), []byte("x\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p := config.Project{Name: "alpha", Path: repo, Base: "main"}
			m := worktree.New(exec.Runner{})
			err := m.Prepare(context.Background(), p, worktree.Tree{Path: filepath.Join(t.TempDir(), "old"), Branch: branch})
			var held *worktree.HeldError
			if !errors.As(err, &held) || held.Holder != moved {
				t.Fatalf("Prepare = %v, want a HeldError for %s", err, moved)
			}
			err = m.Adoptable(context.Background(), p, held.Holder)
			if dirty != errors.Is(err, worktree.ErrDirty) || (!dirty && err != nil) {
				t.Errorf("Adoptable dirty=%v = %v", dirty, err)
			}
			if !dirty {
				if err := m.Prepare(context.Background(), p, worktree.Tree{Path: held.Holder, Branch: branch}); err != nil {
					t.Errorf("Prepare at the adopted path: %v", err)
				}
			}
		})
	}
	t.Run("SP-35_an_unreadable_worktree_is_a_git_error", func(t *testing.T) {
		p := config.Project{Name: "alpha", Path: t.TempDir()}
		if err := worktree.New(exec.Runner{}).Adoptable(context.Background(), p, t.TempDir()); !errors.Is(err, worktree.ErrGit) {
			t.Errorf("Adoptable = %v, want ErrGit", err)
		}
	})
}
