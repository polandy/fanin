//go:build integration

// Package realgit holds internal/sched's tests on real git, apart so that `make integration` does not run the whole
// sched suite for them.
package realgit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
)

// see SCENARIOS MG-43
func TestPureMergeOnRealGit(t *testing.T) {
	origin, tree := filepath.Join(t.TempDir(), "origin"), filepath.Join(t.TempDir(), "tree")
	git := func(dir string, args ...string) string {
		t.Helper()
		res, err := exec.Runner{}.Run(t.Context(), runtime.Cmd{Argv: append([]string{"git", "-C", dir, "-c", "user.name=t",
			"-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...), Timeout: runtime.GitTimeout})
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(res.Stdout))
	}
	commit := func(dir, file, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(dir, "add", file)
		git(dir, "commit", "-q", "-m", "change "+file)
	}
	if err := os.Mkdir(origin, 0o700); err != nil {
		t.Fatal(err)
	}
	git(origin, "init", "-q", "-b", "main")
	commit(origin, "a.txt", "one\n")
	git(origin, "clone", "-q", origin, tree)
	git(tree, "checkout", "-q", "-b", "feat")
	commit(tree, "feat.txt", "feat\n")
	goHead := git(tree, "rev-parse", "HEAD")
	commit(origin, "main.txt", "main\n")
	git(tree, "fetch", "-q", "origin")
	git(tree, "merge", "-q", "--no-edit", "origin/main")
	pure := git(tree, "rev-parse", "HEAD")
	commit(tree, "feat.txt", "edited by hand\n")
	edited := git(tree, "commit-tree", "HEAD^{tree}", "-p", pure+"^1", "-p", pure+"^2", "-m", "merge with an edit")

	for _, tc := range []struct {
		name, commit, parent string
		want                 error
	}{
		{"a_merge_with_a_hand_edit_is_not_pure", edited, "", sched.ErrNotPure},
		{"the_merge_git_made_is_pure", pure, goHead, nil},
	} {
		t.Run("MG-43_"+tc.name, func(t *testing.T) {
			parent, err := sched.GitBranchWork{Runner: exec.Runner{}}.PureMerge(t.Context(), config.Project{Base: "main"},
				tree, tc.commit)
			if !errors.Is(err, tc.want) || parent != tc.parent {
				t.Errorf("PureMerge = %q, %v; want %q, %v", parent, err, tc.parent, tc.want)
			}
		})
	}
}
