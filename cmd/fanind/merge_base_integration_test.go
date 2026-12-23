//go:build integration

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
)

// This lives outside internal/sched, whose whole suite an integration tag there would run unsharded.

// baseRepo is a real git repository, apart from the host's git config.
type baseRepo struct {
	t   *testing.T
	dir string
}

func (r baseRepo) git(args ...string) string {
	r.t.Helper()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv: append([]string{"git", "-C", r.dir}, args...),
		Env: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_SYSTEM=" + os.DevNull,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"},
		Timeout: runtime.GitTimeout,
	})
	if err != nil {
		r.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(res.Stdout))
}

func (r baseRepo) commit(file string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, file), []byte(file+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", "--", file)
	r.git("commit", "-q", "-m", file)
}

func TestMergeBaseOfAMovedBase(t *testing.T) {
	t.Run("BR-18_the_merge_base_of_a_branch_with_two_commits_on_a_moved_base", func(t *testing.T) {
		r := baseRepo{t: t, dir: t.TempDir()}
		r.git("init", "-q", "-b", "main")
		r.commit("a")
		want := r.git("rev-parse", "HEAD")
		r.git("checkout", "-q", "-b", "feat/a1")
		r.commit("b")
		r.commit("c")
		r.git("checkout", "-q", "main")
		r.commit("d")
		r.git("update-ref", "refs/remotes/origin/main", "HEAD")
		r.git("checkout", "-q", "feat/a1")
		got, err := sched.GitBranchWork{Runner: exec.Runner{}}.MergeBase(t.Context(), config.Project{Base: "main"}, r.dir)
		if err != nil || got != want {
			t.Errorf("MergeBase = %q, %v; want %q", got, err, want)
		}
	})
}
