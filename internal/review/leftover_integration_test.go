//go:build integration && linux

package review_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

func realGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv: append([]string{"git", "-c", "user.name=t", "-c", "user.email=t@t", "-C", dir}, args...), Timeout: runtime.GitTimeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(res.Stdout)
}

// see SCENARIOS OC-38: after a restart's leftovers, real git adds the review worktree again.
func TestSweepRealGitOC38(t *testing.T) {
	for _, registered := range []bool{true, false} {
		name := "OC-38_unregistered_leftover_directory"
		if registered {
			name = "OC-38_registered_leftover_worktree"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			realGit(t, dir, "init", "-q")
			realGit(t, dir, "commit", "-q", "--allow-empty", "-m", "i")
			wt := review.Worktree(dir, 42)
			if registered {
				realGit(t, dir, "worktree", "add", "-q", "--detach", wt, "HEAD")
			} else if err := os.MkdirAll(wt, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(wt, "stale.go"), []byte("package stale\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := review.Sweep(context.Background(), exec.Runner{}, dir); err != nil {
				t.Fatalf("Sweep: %v", err)
			}
			if got := realGit(t, dir, "worktree", "list", "--porcelain"); strings.Contains(got, wt) {
				t.Errorf("worktree list still names %s:\n%s", wt, got)
			}
			realGit(t, dir, "worktree", "add", "-q", "--detach", wt, "HEAD")
		})
	}
}
